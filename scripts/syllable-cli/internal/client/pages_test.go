package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeList serves rows the way the API's lists do and records each page asked for.
type fakeList struct {
	mu     sync.Mutex // a page the client gave up on is still being served
	rows   []string
	asked  []string
	before func(f *fakeList, page, limit int, w http.ResponseWriter) (handled bool)
	total  func(f *fakeList) string // the total_count to send; default len(rows)
}

func numberedRows(n int) []string {
	rows := make([]string, n)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"id":%d}`, i+1)
	}
	return rows
}

func (f *fakeList) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	f.mu.Lock()
	f.asked = append(f.asked, fmt.Sprintf("%dx%d", page, limit))
	f.mu.Unlock()
	if f.before != nil && f.before(f, page, limit, w) {
		return
	}
	f.write(w, page, limit)
}

func (f *fakeList) write(w io.Writer, page, limit int) {
	start := min(page*limit, len(f.rows))
	end := min(start+limit, len(f.rows))
	total := strconv.Itoa(len(f.rows))
	if f.total != nil {
		total = f.total(f)
	}
	fmt.Fprintf(w, `{"items":[%s],"page":%d,"page_size":%d,"total_pages":9,"total_count":%s}`,
		strings.Join(f.rows[start:end], ","), page, limit, total)
}

type joinedList struct {
	Items      []map[string]json.Number `json:"items"`
	Page       int                      `json:"page"`
	PageSize   int                      `json:"page_size"`
	TotalPages int                      `json:"total_pages"`
	TotalCount int                      `json:"total_count"`
}

func (l joinedList) ids() []string {
	ids := make([]string, len(l.Items))
	for i, item := range l.Items {
		ids[i] = item["id"].String()
	}
	return ids
}

// readAll runs a whole-list read against f and returns the raw answer, the
// parsed list, and what was printed to stderr.
func readAll(t *testing.T, f *fakeList, path string, timeout time.Duration) ([]byte, joinedList, string, error) {
	t.Helper()
	server := httptest.NewServer(f)
	defer server.Close()
	c := New(server.URL, "test-key")
	c.RequestTimeout = &timeout
	c.AllPages = func(string, string) (string, bool) { return "id", true }

	oldStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	data, _, readErr := c.Get(path)
	w.Close()
	os.Stderr = oldStderr
	printed, _ := io.ReadAll(r)

	var list joinedList
	if readErr == nil && string(data) != "null" {
		if err := json.Unmarshal(data, &list); err != nil {
			t.Fatalf("parsing the joined list: %v\n%s", err, data)
		}
	}
	return data, list, string(printed), readErr
}

func wantIDs(n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = strconv.Itoa(i + 1)
	}
	return ids
}

func TestReadAllPagesJoinsEveryPage(t *testing.T) {
	f := &fakeList{rows: numberedRows(330)}
	_, list, printed, err := readAll(t, f, "/list?page=0&limit=25", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(list.ids(), wantIDs(330)) {
		t.Errorf("rows are missing, repeated, or out of order: %v", list.ids())
	}
	if list.Page != 0 || list.PageSize != 330 || list.TotalPages != 1 || list.TotalCount != 330 {
		t.Errorf("the joined list should describe itself as one full page: %+v", list)
	}
	// Quick pages grow, and each starts where the last one ended.
	if want := []string{"0x25", "1x25", "1x50", "1x100", "2x100", "3x100"}; !reflect.DeepEqual(f.asked, want) {
		t.Errorf("asked for %v, want %v", f.asked, want)
	}
	if printed != "" {
		t.Errorf("unexpected warning: %s", printed)
	}
}

func TestReadAllPagesShrinksSlowPages(t *testing.T) {
	f := &fakeList{rows: numberedRows(28)}
	f.before = func(_ *fakeList, _, limit int, _ http.ResponseWriter) bool {
		if limit > 5 {
			time.Sleep(400 * time.Millisecond)
		}
		return false
	}
	_, list, _, err := readAll(t, f, "/list", 150*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(list.ids(), wantIDs(28)) {
		t.Errorf("rows are missing or repeated: %v", list.ids())
	}
	// It must not grow back to the size that was too slow.
	if want := []string{"0x25", "0x5", "1x5", "2x5", "3x5", "4x5", "5x5"}; !reflect.DeepEqual(f.asked, want) {
		t.Errorf("asked for %v, want %v", f.asked, want)
	}
}

func TestReadAllPagesShrinksAfterGatewayTimeout(t *testing.T) {
	f := &fakeList{rows: numberedRows(7)}
	f.before = func(_ *fakeList, _, limit int, w http.ResponseWriter) bool {
		if limit > 1 {
			w.WriteHeader(http.StatusGatewayTimeout)
			return true
		}
		return false
	}
	_, list, _, err := readAll(t, f, "/list", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(list.ids(), wantIDs(7)) {
		t.Errorf("rows are missing or repeated: %v", list.ids())
	}
}

func TestReadAllPagesGivesUpWhenOneRowIsTooSlow(t *testing.T) {
	f := &fakeList{rows: numberedRows(3)}
	f.before = func(*fakeList, int, int, http.ResponseWriter) bool {
		time.Sleep(200 * time.Millisecond)
		return false
	}
	_, _, _, err := readAll(t, f, "/list", 50*time.Millisecond)
	if !IsTimeout(err) {
		t.Fatalf("want a timeout, got %v", err)
	}
	if want := []string{"0x25", "0x5", "0x1"}; !reflect.DeepEqual(f.asked, want) {
		t.Errorf("asked for %v, want %v", f.asked, want)
	}
}

// An error partway must not look like a complete, shorter list.
func TestReadAllPagesFailsOnAnErrorPartway(t *testing.T) {
	f := &fakeList{rows: numberedRows(60)}
	f.before = func(_ *fakeList, page, _ int, w http.ResponseWriter) bool {
		if page > 0 {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"detail":"no"}`)
			return true
		}
		return false
	}
	_, _, _, err := readAll(t, f, "/list", time.Minute)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		t.Errorf("want the API's 403, got %v", err)
	}
}

func TestReadAllPagesWhenTheListChanges(t *testing.T) {
	t.Run("a row added at the top isn't repeated", func(t *testing.T) {
		f := &fakeList{rows: numberedRows(30)}
		f.before = func(f *fakeList, page, _ int, _ http.ResponseWriter) bool {
			if page == 1 && len(f.rows) == 30 {
				f.rows = append([]string{`{"id":999}`}, f.rows...)
			}
			return false
		}
		_, list, printed, err := readAll(t, f, "/list", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(list.ids(), wantIDs(30)) || printed != "" {
			t.Errorf("got rows %v, warning %q", list.ids(), printed)
		}
	})
	t.Run("an event that arrives doesn't repeat another", func(t *testing.T) {
		f := &fakeList{total: func(*fakeList) string { return "null" }} // events have no ID or total
		for i := 0; i < 30; i++ {
			f.rows = append(f.rows, fmt.Sprintf(`{"timestamp":%d,"kind":7}`, 30-i))
		}
		want := slices.Clone(f.rows)
		f.before = func(f *fakeList, page, _ int, _ http.ResponseWriter) bool {
			if page == 1 && len(f.rows) == 30 {
				f.rows = append([]string{`{"timestamp":31,"kind":7}`}, f.rows...)
			}
			return false
		}
		data, _, _, err := readAll(t, f, "/list", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), `"items":[`+strings.Join(want, ",")+`]`) {
			t.Errorf("want the 30 events from when the read began, got %s", data)
		}
	})
	t.Run("a removed row gives a warning", func(t *testing.T) {
		f := &fakeList{rows: numberedRows(30)}
		f.before = func(f *fakeList, page, _ int, _ http.ResponseWriter) bool {
			if page == 1 && len(f.rows) == 30 {
				f.rows = f.rows[1:]
			}
			return false
		}
		_, list, printed, err := readAll(t, f, "/list", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(printed, "read 29 of 30 items") || list.TotalCount != 30 {
			t.Errorf("the list may be missing a row, so it should say so: warning %q, total %d", printed, list.TotalCount)
		}
	})
}

func TestReadAllPagesWithoutACount(t *testing.T) {
	for _, n := range []int{0, 10, 25, 60} {
		f := &fakeList{rows: numberedRows(n), total: func(*fakeList) string { return "null" }}
		_, list, printed, err := readAll(t, f, "/list", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(list.ids(), wantIDs(n)) || list.TotalCount != n || printed != "" {
			t.Errorf("%d rows: got %d, total %d, warning %q", n, len(list.Items), list.TotalCount, printed)
		}
	}
}

// The API may leave rows out of a page after counting out its size. Without a
// total to compare with, a short page must not be taken for the last one.
func TestReadAllPagesWithoutACountKeepsGoingAfterAShortPage(t *testing.T) {
	f := &fakeList{}
	f.before = func(_ *fakeList, page, limit int, w http.ResponseWriter) bool {
		var rows []string
		for i := page * limit; i < min((page+1)*limit, 200); i++ {
			if i%10 != 0 { // every tenth row is one the caller may not see
				rows = append(rows, fmt.Sprintf(`{"id":%d}`, i))
			}
		}
		fmt.Fprintf(w, `{"items":[%s],"page":%d,"total_count":null}`, strings.Join(rows, ","), page)
		return true
	}
	_, list, _, err := readAll(t, f, "/list", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 180 {
		t.Errorf("read %d of 180 rows, asking for %v", len(list.Items), f.asked)
	}
}

// A row the API counts but doesn't show must not end the read early.
func TestReadAllPagesGoesOnPastHiddenRows(t *testing.T) {
	f := &fakeList{}
	var want []string
	f.before = func(_ *fakeList, page, limit int, w http.ResponseWriter) bool {
		var rows []string
		for i := page*limit + 1; i <= min((page+1)*limit, 330); i++ {
			if i != 10 && (i <= 25 || i > 50) { // the whole second page is hidden
				rows = append(rows, fmt.Sprintf(`{"id":%d}`, i))
			}
		}
		fmt.Fprintf(w, `{"items":[%s],"total_count":330}`, strings.Join(rows, ","))
		return true
	}
	for i := 1; i <= 330; i++ {
		if i != 10 && (i <= 25 || i > 50) {
			want = append(want, strconv.Itoa(i))
		}
	}
	_, list, printed, err := readAll(t, f, "/list", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(list.ids(), want) {
		t.Errorf("read %d of the %d rows it could", len(list.Items), len(want))
	}
	if !strings.Contains(printed, "read 304 of 330 items") || len(f.asked) > 8 {
		t.Errorf("want a warning and big pages, got %q after %v", printed, f.asked)
	}
}

func TestReadAllPagesStopsWhenPageNumbersAreIgnored(t *testing.T) {
	f := &fakeList{}
	f.before = func(f *fakeList, page, limit int, w http.ResponseWriter) bool {
		if page > 20 {
			w.WriteHeader(http.StatusTeapot) // end a read that would never stop
			return true
		}
		// It ignores the page number, yet still repeats it back.
		fmt.Fprintf(w, `{"items":[%s],"page":%d}`, strings.Join(numberedRows(limit), ","), page)
		return true
	}
	_, list, printed, err := readAll(t, f, "/list", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(list.ids(), wantIDs(100)) || !strings.Contains(printed, "kept sending the same ones") {
		t.Errorf("got %d rows and warning %q after %v", len(list.Items), printed, f.asked)
	}
}

// On a busy list, a page can bring nothing new now and then. Only several in a
// row mean the read isn't getting anywhere.
func TestReadAllPagesGoesOnAfterAFewRepeats(t *testing.T) {
	pages := []string{`{"id":1}`, `{"id":1}`, `{"id":1}`, `{"id":2}`, `{"id":1}`, `{"id":2}`, `{"id":3}`, ``}
	f := &fakeList{}
	f.before = func(f *fakeList, _, _ int, w http.ResponseWriter) bool {
		fmt.Fprintf(w, `{"items":[%s]}`, pages[len(f.asked)-1])
		return true
	}
	_, list, printed, err := readAll(t, f, "/list", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(list.ids(), wantIDs(3)) || printed != "" {
		t.Errorf("got rows %v, warning %q", list.ids(), printed)
	}
}

// With only some fields asked for, different rows can look the same. They must
// all be kept, and two pages that look the same aren't the end of the list.
func TestReadAllPagesKeepsRowsThatLookAlike(t *testing.T) {
	f := &fakeList{total: func(*fakeList) string { return "null" }}
	for i := 0; i < 160; i++ {
		f.rows = append(f.rows, `{"kind":7}`)
	}
	_, list, printed, err := readAll(t, f, "/list?fields=kind", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 160 || printed != "" {
		t.Errorf("read %d of 160 rows, warning %q, after %v", len(list.Items), printed, f.asked)
	}
}

func TestReadAllPagesKeepsTheRequestAndTheText(t *testing.T) {
	var queries []string
	f := &fakeList{rows: []string{`{"id":9007199254740993,"name":"<b>Q&A</b>","note":null}`}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query().Get("search_field_values"))
		f.ServeHTTP(w, r)
	}))
	defer server.Close()
	c := New(server.URL, "test-key")
	c.AllPages = func(string, string) (string, bool) { return "id", true }
	data, _, err := c.Get("/list?page=0&limit=25&search_fields=name&search_field_values=a%2Cb+%26+c")
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 1 || queries[0] != "a,b & c" {
		t.Errorf("the search changed on the way: %q", queries)
	}
	if !strings.Contains(string(data), f.rows[0]) {
		t.Errorf("the row changed on the way:\n got %s\nwant %s", data, f.rows[0])
	}
}

func TestReadAllPagesOddAnswers(t *testing.T) {
	answer := func(body string) *fakeList {
		return &fakeList{before: func(_ *fakeList, _, _ int, w http.ResponseWriter) bool {
			io.WriteString(w, body)
			return true
		}}
	}
	if data, _, _, err := readAll(t, answer("null"), "/list", time.Minute); err != nil || string(data) != "null" {
		t.Errorf("an empty list sent as null should pass through, got %q, %v", data, err)
	}
	if _, list, _, err := readAll(t, answer(`{"items":null,"total_count":0}`), "/list", time.Minute); err != nil || list.Items == nil || len(list.Items) != 0 {
		t.Errorf("null items mean an empty list, got %v, %v", list.Items, err)
	}
	for _, body := range []string{`{"id":1}`, `[1,2]`, `not json`} {
		if _, _, _, err := readAll(t, answer(body), "/list", time.Minute); err == nil || !strings.Contains(err.Error(), "without --all") {
			t.Errorf("%s isn't a list and should be refused, got %v", body, err)
		}
	}
}

func TestReadAllPagesDryRunSendsNothing(t *testing.T) {
	f := &fakeList{rows: numberedRows(3)}
	server := httptest.NewServer(f)
	defer server.Close()
	c := New(server.URL, "test-key")
	c.DryRun = true
	c.AllPages = func(string, string) (string, bool) { return "id", true }
	_, _, err := c.Get("/list?page=0&limit=25")
	var dryRun *DryRunResult
	if !errors.As(err, &dryRun) || len(f.asked) != 0 {
		t.Errorf("dry run sent %v, returned %v", f.asked, err)
	}
}
