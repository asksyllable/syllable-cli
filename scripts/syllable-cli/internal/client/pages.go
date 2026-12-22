package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"
)

// pageSizes are the page sizes a whole list is read in. Each one divides the
// next, so the size can change partway without skipping or repeating a row.
var pageSizes = []int{1, 5, 25, 50, 100}

const (
	startingPageSize = 2               // index of 25, the API's own default
	quickPage        = 3 * time.Second // after a page faster than this, try a bigger one
	maxRepeats       = 3               // give up after this many pages of rows already seen
)

// readAllPages reads a whole list and returns it as one page. Some lists take
// the API most of a second per row, so one big page can outlast the request
// timeout. This starts small, lets quick pages grow, and asks again in smaller
// pieces when a page takes too long.
func (c *Client) readAllPages(method, path, idField string, body interface{}) ([]byte, int, error) {
	u, err := url.Parse(path)
	if err != nil {
		return nil, 0, fmt.Errorf("parsing request path: %w", err)
	}
	query := u.Query()
	if c.PagesProgress != nil {
		defer c.PagesProgress(0, 0, true)
	}

	var list map[string]interface{} // the first page; its items are replaced at the end
	items := []json.RawMessage{}
	seen := map[string]bool{}
	counted := 0 // rows the API counted when the read began
	repeats := 0 // pages in a row that brought nothing new
	size, largest := startingPageSize, len(pageSizes)-1
	for offset := 0; ; {
		limit := pageSizes[size]
		query.Set("page", strconv.Itoa(offset/limit))
		query.Set("limit", strconv.Itoa(limit))
		u.RawQuery = query.Encode()

		started := time.Now()
		data, status, err := c.do(method, u.String(), body)
		took := time.Since(started)
		if err != nil {
			if size > 0 && tookTooLong(err) {
				size--
				largest = size
				continue
			}
			return data, status, err
		}
		if list == nil && bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
			return data, status, nil // some lists answer null when they are empty
		}

		var page struct {
			Items      json.RawMessage `json:"items"`
			TotalCount *int            `json:"total_count"`
		}
		var rows []json.RawMessage
		if json.Unmarshal(data, &page) != nil || json.Unmarshal(page.Items, &rows) != nil {
			return nil, status, errors.New("the API didn't answer with a list, so its pages can't be read. Run the command without --all")
		}
		if list == nil {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(data, &fields); err != nil {
				return nil, status, fmt.Errorf("parsing the list: %w", err)
			}
			list = make(map[string]interface{}, len(fields))
			for name, value := range fields {
				list[name] = value
			}
			if page.TotalCount != nil {
				counted = *page.TotalCount
			}
		}

		before := len(items)
		for _, row := range rows {
			id := rowID(row, idField)
			if id == "" && !query.Has("fields") {
				id = string(row) // events have no ID; two full rows are never the same
			}
			if id != "" {
				if seen[id] {
					continue // it moved to a later page while the list was being read
				}
				seen[id] = true
			}
			items = append(items, row)
		}
		if c.PagesProgress != nil {
			c.PagesProgress(len(items), counted, false)
		}

		// The API leaves hidden rows out before it cuts a list into pages, so an
		// empty page is the end. A total can end the read sooner, or show that
		// there is more after a gap.
		more := len(rows) > 0
		if page.TotalCount != nil {
			more = len(items) < *page.TotalCount && (more || offset+limit < *page.TotalCount)
		}
		if len(rows) > 0 && len(items) == before {
			repeats++
		} else {
			repeats = 0
		}
		if !more || repeats == maxRepeats {
			break
		}
		offset += limit
		if took < quickPage && size < largest && offset%pageSizes[size+1] == 0 {
			size++
		}
	}

	switch {
	case len(items) < counted:
		fmt.Fprintf(os.Stderr, "warning: read %d of %d items. Some were removed while the list was being read, or the API counts items it doesn't show. Run this again to check.\n", len(items), counted)
	case repeats == maxRepeats:
		fmt.Fprintf(os.Stderr, "warning: stopped at %d items, because the API kept sending the same ones. The list may be longer.\n", len(items))
	}
	list["items"] = items
	list["page"] = 0
	list["page_size"] = len(items)
	list["total_pages"] = 1
	list["total_count"] = max(len(items), counted)

	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false) // keep text such as "<b>" as the API sent it
	if err := encoder.Encode(list); err != nil {
		return nil, 0, fmt.Errorf("joining the pages: %w", err)
	}
	return out.Bytes(), http.StatusOK, nil
}

// rowID returns the raw value of a row's identifying field, or "" if the row
// doesn't have it.
func rowID(row json.RawMessage, field string) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(row, &fields) != nil {
		return ""
	}
	if id := string(fields[field]); id != "null" {
		return id
	}
	return ""
}

// tookTooLong reports whether a request ran out of time, here or at the API's
// own gateway.
func tookTooLong(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusGatewayTimeout
	}
	return IsTimeout(err)
}

// IsTimeout reports whether a request got no answer before its time limit.
func IsTimeout(err error) bool {
	var timeout interface{ Timeout() bool }
	return errors.As(err, &timeout) && timeout.Timeout()
}
