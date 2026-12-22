package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/asksyllable/syllable-cli/internal/client"
	"github.com/spf13/cobra"
)

// The safety switches are environment variables, so a person can set them for a
// terminal, a script, or an AI agent. With none set, nothing changes. They guard
// against mistakes; they aren't access control.
const (
	readOnlyVar    = "SYLLABLE_READONLY"     // true refuses every change
	allowDeleteVar = "SYLLABLE_ALLOW_DELETE" // false refuses every delete
	writeLogVar    = "SYLLABLE_WRITE_LOG"    // a file that gets a line per change
)

type safetySettings struct {
	readOnly    bool
	allowDelete bool
	writeLog    string
}

func readSafetySettings() (safetySettings, error) {
	var s safetySettings
	var err error
	if s.readOnly, err = boolSetting(readOnlyVar, false); err != nil {
		return s, err
	}
	if s.allowDelete, err = boolSetting(allowDeleteVar, true); err != nil {
		return s, err
	}
	s.writeLog = strings.TrimSpace(os.Getenv(writeLogVar))
	if rest, ok := strings.CutPrefix(s.writeLog, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return s, fmt.Errorf("%s: %w", writeLogVar, err)
		}
		s.writeLog = filepath.Join(home, rest)
	}
	if s.writeLog != "" && !filepath.IsAbs(s.writeLog) {
		return s, fmt.Errorf("%s must be a full path, not %q, so every change lands in the same file", writeLogVar, s.writeLog)
	}
	return s, nil
}

// boolSetting refuses a value it doesn't know, so a typo can't quietly leave a
// switch off.
func boolSetting(name string, unset bool) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "":
		return unset, nil
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	}
	return unset, fmt.Errorf("%s must be true or false, not %q", name, os.Getenv(name))
}

const (
	accessRead   = "read"
	accessWrite  = "write"
	accessDelete = "delete"
)

// readOnlyPosts are the operations that use POST without changing anything in
// the org's setup: lookups that take a body, test conversations, and voice
// samples. An insight tool test isn't one: it runs the real tool.
var readOnlyPosts = map[string]bool{
	"channels_twilio_numbers_a2p_compliance_check": true,
	"generate_session_recording_urls":              true,
	"language_groups_create_voice_sample":          true,
	"outbound_campaign_excluded_dates":             true,
	"post_card_click_event":                        true,
	"post_get_dashboard":                           true,
	"post_list_dashboard":                          true,
	"post_session_events_dashboard":                true,
	"post_session_summary_dashboard":               true,
	"post_session_transfers_dashboard":             true,
	"post_sessions_dashboard":                      true,
	"send_test_message":                            true,
	"voice_groups_create_voice_sample":             true,
}

// deleteWord finds deletes that don't use DELETE, such as remove-requests.
var deleteWord = regexp.MustCompile(`(?i)(^|[^a-z])(delete|remove|purge)([^a-z]|$)`)

// operationAccess says whether an operation reads, writes, or deletes. Anything
// not known to be a read counts as a write, so a new operation is covered the
// day its command ships.
func operationAccess(op sdkOperation) string {
	switch {
	case op.Method == http.MethodGet || op.Method == http.MethodHead || op.Method == http.MethodOptions || readOnlyPosts[op.ID]:
		return accessRead
	case op.Method == http.MethodDelete || deleteWord.MatchString(op.ID) || deleteWord.MatchString(op.Path):
		return accessDelete
	}
	return accessWrite
}

func requestAccess(method, path string) string {
	op, ok := findSDKOperation(method, path)
	if !ok {
		op = sdkOperation{Method: method, Path: path}
	}
	return operationAccess(op)
}

// refusedError is a request that a safety switch stopped before it was sent.
type refusedError struct{ message, hint string }

func (e *refusedError) Error() string { return e.message }

func (s safetySettings) check(access, command string) error {
	switch {
	case access == accessRead:
		return nil
	case s.readOnly:
		return &refusedError{
			fmt.Sprintf("nothing was sent. Read-only mode is on (%s), and `%s` makes a change", readOnlyVar, command),
			"Add --dry-run to see what it would send. Turning read-only mode off is up to the person who set it.",
		}
	case access == accessDelete && !s.allowDelete:
		return &refusedError{
			fmt.Sprintf("nothing was sent. Deletes are off (%s=false), and `%s` deletes", allowDeleteVar, command),
			fmt.Sprintf("Add --dry-run to see what it would send. If this exact delete was approved, put %s=true in front of the command.", allowDeleteVar),
		}
	}
	return nil
}

// applySafetySettings makes a command follow the switches. It checks before the
// command asks for confirmation or reads a file, and again at the one point
// every request passes, for commands that send more than one.
func applySafetySettings(c *client.Client, cmd *cobra.Command, args []string) error {
	settings, err := readSafetySettings()
	if err != nil {
		return err
	}
	// With --validate-only, the API checks a file and saves nothing.
	validateOnly, _ := cmd.Flags().GetBool("validate-only")
	if dryRun || validateOnly || !settings.readOnly && settings.allowDelete && settings.writeLog == "" {
		return nil
	}
	command := strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
	operations, err := loadSDKOperations()
	if err != nil {
		return err
	}
	if op, ok := operations[cmd.Annotations["syllable.sdk.operation"]]; ok {
		if err := settings.check(operationAccess(op), command); err != nil {
			return err
		}
	}
	c.Guard = func(method, path string) (func(*http.Response, error, bool), error) {
		access := requestAccess(method, path)
		if err := settings.check(access, command); err != nil {
			return nil, err
		}
		if access == accessRead || settings.writeLog == "" {
			return nil, nil
		}
		return logWrite(settings.writeLog, method, command, args)
	}
	return nil
}

// printSafetySettings tells status readers which switches are on.
func printSafetySettings() error {
	settings, err := readSafetySettings()
	if err != nil {
		return err
	}
	if settings.readOnly {
		fmt.Printf("Read-only:   on, changes are refused (%s)\n", readOnlyVar)
	}
	if !settings.allowDelete {
		fmt.Printf("Deletes:     refused (%s=false)\n", allowDeleteVar)
	}
	if settings.writeLog != "" {
		fmt.Printf("Write log:   %s (%s)\n", settings.writeLog, writeLogVar)
	}
	return nil
}

// writeLogLine is one line of the write log. It never holds what was sent.
type writeLogLine struct {
	Time     string `json:"time"`
	Org      string `json:"org"`
	Env      string `json:"env"`
	Command  string `json:"command"`
	Resource string `json:"resource,omitempty"` // the IDs or name the command was given
	Created  string `json:"created,omitempty"`  // the new item's ID
	Result   string `json:"result"`             // ok, failed, or unknown
	Status   int    `json:"status,omitempty"`   // the API's HTTP status, if it answered
}

// logWrite opens the log before a write is sent, so a write that can't be
// recorded isn't sent. The function it returns adds the line once the request
// is over. A write that is interrupted while waiting for its answer may still
// have gone through, so it gets a line too.
func logWrite(path, method, command string, args []string) (func(*http.Response, error, bool), error) {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, &refusedError{
			fmt.Sprintf("nothing was sent. The write log (%s) can't be opened: %v", writeLogVar, err),
			"Every change must be logged while the write log is on. Check that its folder exists and that you can write to it.",
		}
	}
	line := writeLogLine{
		Time:     time.Now().UTC().Format(time.RFC3339),
		Org:      logOrg(),
		Env:      resolveEnvName(),
		Command:  command,
		Resource: maskPersonal(strings.Join(args, " ")),
	}
	if line.Env == "" {
		line.Env = "prod"
	}
	var once sync.Once
	record := func(line writeLogLine) {
		once.Do(func() {
			defer file.Close()
			encoded, err := json.Marshal(line)
			if err == nil {
				_, err = file.Write(append(encoded, '\n'))
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "warning: this change was sent, but it couldn't be added to the write log: %v\n", err)
			}
		})
	}

	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	over := make(chan struct{})
	go func(line writeLogLine) {
		select {
		case <-interrupted:
			line.Result = "unknown"
			record(line)
			os.Exit(130)
		case <-over:
		}
	}(line)

	return func(resp *http.Response, err error, retried bool) {
		signal.Stop(interrupted)
		close(over)
		line.Result, line.Status = writeResult(resp, err)
		if retried && line.Result == "failed" {
			line.Result = "unknown" // an earlier try may have gone through
		}
		if line.Result == "ok" {
			id := answeredID(resp)
			switch {
			case id == "" || slices.Contains(args, id):
			case method == http.MethodPost:
				line.Created = maskPersonal(id)
			case line.Resource == "":
				line.Resource = maskPersonal(id)
			}
		}
		record(line)
	}, nil
}

// writeResult says how a write ended. It is "unknown" when the change may or
// may not have gone through.
func writeResult(resp *http.Response, err error) (result string, status int) {
	var connection *net.OpError
	switch {
	case errors.As(err, &connection) && connection.Op == "dial":
		return "failed", 0 // it never reached the API
	case err != nil || resp == nil:
		return "unknown", 0
	case resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusGatewayTimeout:
		return "unknown", resp.StatusCode // a gateway gave up on the API
	case resp.StatusCode >= 400:
		return "failed", resp.StatusCode
	}
	return "ok", resp.StatusCode
}

// answeredID returns the ID in the API's answer, or "" if it has none. It leaves
// the answer readable for the command.
func answeredID(resp *http.Response) string {
	data, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	resp.Body = io.NopCloser(io.MultiReader(bytes.NewReader(data), failingReader{readErr}))

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber() // keep long IDs exact
	var answer map[string]interface{}
	if decoder.Decode(&answer) != nil {
		return ""
	}
	for _, key := range []string{"id", "batch_id", "job_id"} {
		if id := answer[key]; id != nil {
			return fmt.Sprint(id)
		}
	}
	return ""
}

// failingReader ends a replayed answer the way the original ended.
type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	return 0, io.EOF
}

// logOrg names the org for the write log. A key from the environment doesn't
// say which org it belongs to.
func logOrg() string {
	if os.Getenv("SYLLABLE_API_KEY") != "" {
		return "(from SYLLABLE_API_KEY)"
	}
	return currentOrg()
}

var (
	emailPattern = regexp.MustCompile(`[^\s@/]+@[^\s@/]+`)
	phonePattern = regexp.MustCompile(`\+\d{7,}`)
)

// maskPersonal hides most of any email address or phone number, because some
// commands take a user's email as the ID.
func maskPersonal(text string) string {
	text = emailPattern.ReplaceAllStringFunc(text, func(email string) string {
		name, domain, _ := strings.Cut(email, "@")
		return string([]rune(name)[:1]) + "***@" + domain
	})
	return phonePattern.ReplaceAllStringFunc(text, func(phone string) string {
		return "+***" + phone[len(phone)-4:]
	})
}
