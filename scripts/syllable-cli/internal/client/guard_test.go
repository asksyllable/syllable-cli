package client

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every way of sending a request must ask Guard first, or a safety switch would
// have a hole.
func TestGuardSeesEveryKindOfRequest(t *testing.T) {
	reached := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer server.Close()
	file := filepath.Join(t.TempDir(), "upload.csv")
	if err := os.WriteFile(file, []byte("a,b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const path = "/things/a%2Fb"
	sends := map[string]func(*Client) error{
		"GET":       func(c *Client) error { _, _, err := c.Get(path + "?q=1"); return err },
		"GET large": func(c *Client) error { _, _, err := c.GetStream(path); return err },
		"POST":      func(c *Client) error { _, _, err := c.Post(path, map[string]int{"a": 1}); return err },
		"POST slow": func(c *Client) error { _, _, err := c.PostWithTimeout(path, nil, time.Minute); return err },
		"POST file": func(c *Client) error { _, _, err := c.PostMultipart(path, "file", file); return err },
		"PUT":       func(c *Client) error { _, _, err := c.Put(path, nil); return err },
		"PUT file":  func(c *Client) error { _, _, err := c.PutMultipart(path, "file", file); return err },
		"PUT form": func(c *Client) error {
			_, _, err := c.PutMultipartForm(path, map[string]string{"a": "b"}, "file", file)
			return err
		},
		"DELETE":      func(c *Client) error { _, _, err := c.Delete(path); return err },
		"DELETE body": func(c *Client) error { _, _, err := c.DeleteWithBody(path, []int{1}); return err },
		"DELETE form": func(c *Client) error { _, _, err := c.DeleteWithForm(path, map[string]string{"a": "b"}); return err },
	}
	refusal := errors.New("refused")
	for name, send := range sends {
		c := New(server.URL+"/base/", "k")
		c.BaseURL = server.URL + "/base"
		var asked []string
		c.Guard = func(method, path string) (func(*http.Response, error, bool), error) {
			asked = append(asked, method+" "+path)
			return nil, refusal
		}
		reached = 0
		if err := send(c); !errors.Is(err, refusal) || reached != 0 {
			t.Errorf("%s: a refused request returned %v and reached the API %d times", name, err, reached)
		}
		if want := strings.Fields(name)[0] + " " + path; len(asked) != 1 || asked[0] != want {
			t.Errorf("%s: Guard was asked about %q, want %q", name, asked, want)
		}

		heard := 0
		c.Guard = func(string, string) (func(*http.Response, error, bool), error) {
			return func(resp *http.Response, err error, _ bool) {
				if err == nil && resp.StatusCode == http.StatusOK {
					heard++
				}
			}, nil
		}
		if err := send(c); err != nil || reached != 1 || heard != 1 {
			t.Errorf("%s: an allowed request returned %v, reached the API %d times, and was reported %d times", name, err, reached, heard)
		}

		c.DryRun = true
		c.Guard = func(string, string) (func(*http.Response, error, bool), error) {
			t.Errorf("%s: a dry run sends nothing, so it needs no permission", name)
			return nil, nil
		}
		var dryRun *DryRunResult
		if err := send(c); !errors.As(err, &dryRun) {
			t.Errorf("%s: dry run returned %v", name, err)
		}
	}
}
