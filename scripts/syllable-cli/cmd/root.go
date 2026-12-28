package cmd

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/asksyllable/syllable-cli/internal/client"
	"github.com/asksyllable/syllable-cli/internal/output"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// Version is set at build time via -ldflags "-X github.com/asksyllable/syllable-cli/cmd.Version=x.y.z"
var Version = "dev"

var (
	cfgFile               string
	orgName               string
	envName               string
	outputFmt             string
	dryRun                bool
	debugMode             bool
	fieldsFlag            string
	assumeYes             bool
	apiClient             *client.Client
	requestTimeout        time.Duration
	retries               int
	retryWrites           bool
	retryDelay            time.Duration
	retryMaxDelay         time.Duration
	retryExponent         float64
	retryMaxElapsedTime   time.Duration
	retryConnectionErrors bool
	retryStatuses         []string
	userAgent             string
	uploadFilename        string
	uploadContentType     string
)

// rootCmd is the base command for the syllable CLI.
var rootCmd = &cobra.Command{
	Use:          "syllable",
	Version:      Version,
	Short:        "Syllable CLI - manage your Syllable AI platform",
	SilenceUsage: true,
	Long: `syllable is a CLI tool for managing your Syllable AI platform resources.

It supports agents, experiments, channels, conversations, prompts, tools, sessions,
outbound campaigns, users, directory, insights, custom messages, language groups, and organizations.

Feedback: https://github.com/asksyllable/syllable-cli/issues`,
	Example: `  # List agents
  syllable agents list

  # Get JSON output for scripting
  syllable agents get 42 --output json

  # Use a specific org and environment
  syllable --org acme --env staging agents list

  # Enable shell completion (bash)
  syllable completion bash > /etc/bash_completion.d/syllable

  # Enable shell completion (zsh)
  syllable completion zsh > "${fpath[1]}/_syllable"`,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if cmd == nil {
			return nil
		}
		if err := validateOutputFmt(); err != nil {
			return err
		}
		// Skip for commands that don't need auth. Cobra invokes this for each command in
		// the chain (root → completion → zsh); for the leaf we see cmd.Name()=="zsh", so
		// check this command and all ancestors. Also skip when root runs with no args
		// (e.g. "syllable" or "syllable --version").
		if cmdRequiresNoAuth(cmd) {
			return nil
		}
		if cmd.Root() == cmd && len(args) == 0 {
			return nil
		}
		if err := initClient(cmd); err != nil {
			return err
		}
		return applySafetySettings(apiClient, cmd, args)
	},
}

// Execute runs the root command.
func Execute() {
	rootCmd.SilenceErrors = true
	cmd, err := rootCmd.ExecuteC()
	if err != nil {
		var dryRun *client.DryRunResult
		if errors.As(err, &dryRun) {
			output.PrintJSON(dryRun.Output)
			return
		}
		printError(cmd, err)
		os.Exit(1)
	}
}

func printError(cmd *cobra.Command, err error) {
	hint := hintForError(cmd, err)
	var refused *refusedError
	if errors.As(err, &refused) {
		err = refused // drop wording that suggests a request was sent
	}
	if getOutputFmt() == "json" {
		var apiErr *client.APIError
		if errors.As(err, &apiErr) {
			var detail json.RawMessage
			if json.Unmarshal(apiErr.Body, &detail) == nil {
				obj := map[string]interface{}{
					"status_code": apiErr.StatusCode,
					"detail":      detail,
				}
				if hint != "" {
					obj["hint"] = hint
				}
				out, _ := json.Marshal(map[string]interface{}{"error": obj})
				fmt.Fprintln(os.Stderr, string(out))
				return
			}
		}
		obj := map[string]interface{}{"message": err.Error()}
		if hint != "" {
			obj["hint"] = hint
		}
		out, _ := json.Marshal(map[string]interface{}{"error": obj})
		fmt.Fprintln(os.Stderr, string(out))
		return
	}
	fmt.Fprintln(os.Stderr, "Error:", err)
	if hint != "" {
		fmt.Fprintln(os.Stderr, "Hint: "+hint)
	}
}

// hintForError returns an actionable suggestion for common errors. cmd is the
// command that failed, used to tailor hints; it may be nil.
func hintForError(cmd *cobra.Command, err error) string {
	var refused *refusedError
	if errors.As(err, &refused) {
		return refused.hint
	}
	// Non-API errors: missing required flags
	msg := err.Error()
	if strings.Contains(msg, "required flags") || strings.Contains(msg, "use --file") {
		return "Use `syllable schema list` to browse schemas, then `syllable schema get <TypeName>` to see all fields."
	}

	var apiErr *client.APIError
	if !errors.As(err, &apiErr) {
		if client.IsTimeout(err) {
			return hintTimeout(cmd)
		}
		return ""
	}

	switch apiErr.StatusCode {
	case 401:
		return "Your API key may be invalid or expired. Verify it with: syllable users me"
	case 403:
		return "You don't have permission for this action. Check: syllable permissions list"
	case 404:
		return hint404(cmd)
	case 409:
		return hint409(cmd, apiErr.Body)
	case 422:
		return hint422(apiErr.Body)
	case 400:
		// A 400 is usually the server refusing a well-formed request (a platform
		// error or a business rule), so its own message stands alone. Only a
		// field-level validation body earns the schema hint (#212).
		if len(validationFields(apiErr.Body)) > 0 {
			return hint422(apiErr.Body)
		}
		return ""
	case 500, 502, 503, 504:
		return "Server error. This may be temporary — try again shortly."
	}
	return ""
}

// hintTimeout says what to do when the API didn't answer in time. A change that
// timed out may still have been saved, so it warns against sending it again.
func hintTimeout(cmd *cobra.Command) string {
	const moreTime = "allow more time with --request-timeout 2m"
	if cmd == nil {
		return "The API took too long to answer. To wait longer, " + moreTime + "."
	}
	operations, _ := loadSDKOperations()
	if op, ok := operations[cmd.Annotations["syllable.sdk.operation"]]; ok && op.Method != "GET" {
		return "The API took too long to answer, so this may or may not have gone through. Check before running it again. To wait longer, " + moreTime + "."
	}
	if all := cmd.Flags().Lookup(allPagesFlag); all != nil && !all.Changed {
		return "The API took too long to answer. Read the list in small pages with --all, or " + moreTime + "."
	}
	return "The API took too long to answer. To wait longer, " + moreTime + "."
}

// hint404 builds a 404 hint aware of which command failed. A 404 from `list`
// means the org genuinely has nothing configured — pointing the user at `list`
// would be a wild goose chase, so the API's own detail message stands alone.
// Name-keyed commands (`get <tool-name>`, `update <user-email>`) steer users to
// the right column instead of blaming an ID.
func hint404(cmd *cobra.Command) string {
	if cmd == nil {
		return "Resource not found. Use the `list` subcommand to find valid IDs."
	}
	if cmd.Name() == "list" {
		return ""
	}
	listPath := siblingListPath(cmd)
	switch {
	case strings.Contains(cmd.Use, "-name>"):
		if listPath != "" {
			return fmt.Sprintf("This command takes a name, not a numeric ID — copy the NAME column from `%s`.", listPath)
		}
		return "This command takes a name, not a numeric ID."
	case strings.Contains(cmd.Use, "-email>"):
		if listPath != "" {
			return fmt.Sprintf("This command takes an email address — copy the EMAIL column from `%s`.", listPath)
		}
		return "This command takes an email address, not a numeric ID."
	case listPath != "":
		return fmt.Sprintf("Resource not found. Use `%s` to find valid IDs.", listPath)
	}
	return "Resource not found. Use the `list` subcommand to find valid IDs."
}

// siblingListPath returns the full command path of the `list` sibling of cmd
// (e.g. "syllable tools list"), or "" when cmd has no list sibling.
func siblingListPath(cmd *cobra.Command) string {
	return siblingPath(cmd, "list")
}

// siblingPath returns the full path of the named sibling command, or "".
func siblingPath(cmd *cobra.Command, name string) string {
	if cmd == nil || cmd.Parent() == nil {
		return ""
	}
	for _, sib := range cmd.Parent().Commands() {
		if sib.Name() == name {
			return sib.CommandPath()
		}
	}
	return ""
}

// hint409 tells a stale edit apart from a duplicate name. Both are 409s, but a
// save with an outdated expected_version ("This Message has changed") is not a
// name clash, so only a body that reads like one gets the name hint (#240).
// The server's own detail is printed with the error either way.
func hint409(cmd *cobra.Command, body []byte) string {
	detail := strings.ToLower(string(body))
	list, get := "the `list` subcommand", "`get`"
	if p := siblingPath(cmd, "list"); p != "" {
		list = "`" + p + "`"
	}
	if p := siblingPath(cmd, "get"); p != "" {
		get = "`" + p + "`"
	}
	switch {
	case strings.Contains(detail, "changed") || strings.Contains(detail, "version"):
		return fmt.Sprintf("Someone saved a newer version since you fetched it. Fetch it again with %s, reapply your edit, and retry (send the current `version_number` as `expected_version` where the body has one).", get)
	case strings.Contains(detail, "exist") || strings.Contains(detail, "duplicate") || strings.Contains(detail, "unique") || strings.Contains(detail, "in use"):
		return fmt.Sprintf("A resource with this name already exists. Use %s to find it.", list)
	}
	return fmt.Sprintf("The request conflicts with the resource's current state, such as a name already in use or a newer saved edit. Check %s for a duplicate, or fetch it again with %s and retry.", list, get)
}

// validationFields returns the fields a FastAPI validation error body names
// ({"detail": [{"loc": [..., "field"], "msg": ...}]}), or nil for any other body.
func validationFields(body []byte) []string {
	var resp struct {
		Detail []struct {
			Loc []interface{} `json:"loc"`
		} `json:"detail"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return nil
	}
	var fields []string
	for _, d := range resp.Detail {
		if len(d.Loc) > 0 {
			fields = append(fields, fmt.Sprint(d.Loc[len(d.Loc)-1]))
		}
	}
	return fields
}

// hint422 returns the validation hint, naming the failing fields when the
// body lists them.
func hint422(body []byte) string {
	if fields := validationFields(body); len(fields) > 0 {
		return fmt.Sprintf("Validation failed on: %s. Use `syllable schema list` to find the schema, then `syllable schema get <TypeName>` to see required fields.", strings.Join(fields, ", "))
	}
	return "Validation failed. Use `syllable schema list` to find the schema for this resource, then `syllable schema get <TypeName>` to see required fields."
}

// noAuthCommandNames is the set of Cobra command names that run without API
// config. schema reads only the embedded spec (#211).
var noAuthCommandNames = map[string]struct{}{
	"help": {}, "completion": {}, "version": {}, "setup": {}, "status": {}, "envs": {},
	"__operations": {}, "schema": {},
}

// cmdRequiresNoAuth reports whether the command or any ancestor is a no-auth command
// (help, completion, version, setup). Used so that e.g. "syllable completion zsh" works
// without ~/.syllable/config.yaml or SYLLABLE_API_KEY.
func cmdRequiresNoAuth(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if _, ok := noAuthCommandNames[c.Name()]; ok {
			return true
		}
	}
	return false
}

func init() {
	cobra.OnInitialize(initConfig)

	// Global flags
	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default: ~/.syllable/config.yaml)")
	rootCmd.PersistentFlags().StringVar(&orgName, "org", "", "Organization name, or another name you gave it in setup (e.g. sandbox)")
	rootCmd.PersistentFlags().StringVar(&envName, "env", "", "Named environment — sets base URL from config (default: SYLLABLE_ENV, then default_env, then prod)")
	rootCmd.PersistentFlags().StringVarP(&outputFmt, "output", "o", "table", "Output format: table or json")
	rootCmd.PersistentFlags().BoolVar(&dryRun, "dry-run", false, "Print the request that would be sent without executing it")
	rootCmd.PersistentFlags().BoolVar(&debugMode, "debug", false, "Print HTTP request and response details to stderr")
	rootCmd.PersistentFlags().StringVar(&fieldsFlag, "fields", "", "Comma-separated columns to show in table output (e.g. id,name,type)")
	rootCmd.PersistentFlags().BoolVarP(&assumeYes, "yes", "y", false, "Skip the confirmation prompt on destructive commands (for non-interactive use)")
	rootCmd.PersistentFlags().DurationVar(&requestTimeout, "request-timeout", 0, "Override the HTTP timeout (e.g. 45s); explicit 0 disables it")
	rootCmd.PersistentFlags().IntVar(&retries, "retries", 0, "Additional attempts for retryable responses (default: none)")
	rootCmd.PersistentFlags().BoolVar(&retryWrites, "retry-writes", false, "Allow retrying mutating requests when --retries is enabled")
	rootCmd.PersistentFlags().DurationVar(&retryDelay, "retry-delay", 500*time.Millisecond, "Initial retry backoff delay")
	rootCmd.PersistentFlags().DurationVar(&retryMaxDelay, "retry-max-delay", time.Minute, "Maximum retry delay (0 disables the cap)")
	rootCmd.PersistentFlags().Float64Var(&retryExponent, "retry-exponent", 1.5, "Exponent applied to the retry attempt number for backoff")
	rootCmd.PersistentFlags().DurationVar(&retryMaxElapsedTime, "retry-max-elapsed-time", time.Hour, "Maximum elapsed time for retries (0 disables the cap)")
	rootCmd.PersistentFlags().BoolVar(&retryConnectionErrors, "retry-connection-errors", false, "Retry transport/time-out errors when --retries is enabled")
	rootCmd.PersistentFlags().StringSliceVar(&retryStatuses, "retry-statuses", []string{"429", "500", "502", "503", "504"}, "Retryable HTTP statuses or ranges (e.g. 429,5xx)")
	rootCmd.PersistentFlags().StringVar(&userAgent, "user-agent", "", "Override the HTTP User-Agent")
	rootCmd.PersistentFlags().StringVar(&uploadFilename, "upload-filename", "", "Override the filename on multipart uploads (useful with --file -)")
	rootCmd.PersistentFlags().StringVar(&uploadContentType, "upload-content-type", "", "Override multipart file MIME type (default: inferred from filename)")

	// Bind flags to viper
	viper.BindPFlag("org", rootCmd.PersistentFlags().Lookup("org"))
	viper.BindPFlag("env", rootCmd.PersistentFlags().Lookup("env"))
	// Without this, SYLLABLE_ENV=dev is silently ignored and requests go to
	// default_env, usually prod. An explicit --env still wins.
	viper.BindEnv("env", "SYLLABLE_ENV")
	viper.BindPFlag("output", rootCmd.PersistentFlags().Lookup("output"))

	addHandWrittenCommands(rootCmd)
	if err := bindSDKQueryParameters(rootCmd); err != nil {
		panic(err)
	}
	// After the hand-written tree, so a hand-written command always wins a name.
	registerGeneratedCommands(rootCmd)
}

// addHandWrittenCommands registers every reviewed command group. Tests reuse it
// to build a fresh tree.
func addHandWrittenCommands(root *cobra.Command) {
	root.AddCommand(setupCmd())
	root.AddCommand(statusCmd())
	root.AddCommand(envsCmd())
	root.AddCommand(agentsCmd())
	root.AddCommand(experimentsCmd())
	root.AddCommand(channelsCmd())
	root.AddCommand(conversationsCmd())
	root.AddCommand(promptsCmd())
	root.AddCommand(modelsCmd())
	root.AddCommand(toolsCmd())
	root.AddCommand(sessionsCmd())
	root.AddCommand(outboundCmd())
	root.AddCommand(usersCmd())
	root.AddCommand(directoryCmd())
	root.AddCommand(insightsCmd())
	root.AddCommand(customMessagesCmd())
	root.AddCommand(languageGroupsCmd())
	root.AddCommand(organizationsCmd())
	root.AddCommand(schemaCmd())
	root.AddCommand(dataSourcesCmd())
	root.AddCommand(voiceGroupsCmd())
	root.AddCommand(servicesCmd())
	root.AddCommand(rolesCmd())
	root.AddCommand(incidentsCmd())
	root.AddCommand(pronunciationsCmd())
	root.AddCommand(sessionLabelsCmd())
	root.AddCommand(sessionDebugCmd())
	root.AddCommand(takeoutsCmd())
	root.AddCommand(eventsCmd())
	root.AddCommand(permissionsCmd())
	root.AddCommand(conversationConfigCmd())
	root.AddCommand(dashboardsCmd())
	root.AddCommand(bridgePhrasesCmd())
	root.AddCommand(operationsDumpCmd())
}

func initConfig() {
	if cfgFile != "" {
		viper.SetConfigFile(cfgFile)
	} else {
		home, err := os.UserHomeDir()
		if err == nil {
			configDir := filepath.Join(home, ".syllable")
			viper.AddConfigPath(configDir)
			viper.SetConfigName("config")
			viper.SetConfigType("yaml")
		}
	}

	// Defaults
	viper.SetDefault("output", "table")

	// Read config file. A missing file is expected (env-var auth or first run),
	// but any other error — most importantly malformed YAML — is surfaced so the
	// user isn't misdirected to "not configured" when the real problem is a
	// broken config file (#133).
	if err := viper.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if !errors.As(err, &notFound) && !os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "warning: could not read config %s: %v\n", viper.ConfigFileUsed(), err)
		}
	}
}

func initClient(commands ...*cobra.Command) error {
	if err := validateTransportOptions(); err != nil {
		return err
	}
	baseURL, err := resolveBaseURL()
	if err != nil {
		return err
	}
	key, err := resolveAPIKey()
	if err != nil {
		return err
	}

	anonymous := len(commands) > 0 && sdkAnonymousRequest(commands[0])
	if key == "" && !anonymous {
		return errors.New("not configured — run `syllable setup` and select an org with --org <name>, or set SYLLABLE_API_KEY for non-interactive use")
	}

	warnIfInsecureBaseURL(baseURL)
	apiClient = client.New(baseURL, key)
	apiClient.DryRun = dryRun
	apiClient.Verbose = debugMode
	apiClient.Preflight = specPreflight
	apiClient.RequestAccept = sdkRequestAccept
	apiClient.DeleteReasonRequired = sdkDeleteReasonRequired
	if len(commands) > 0 && commands[0].Flag("request-timeout") != nil && commands[0].Flag("request-timeout").Changed {
		timeout := requestTimeout
		apiClient.RequestTimeout = &timeout
	}
	apiClient.Retries = retries
	apiClient.RetryWrites = retryWrites
	apiClient.RetryDelay = retryDelay
	apiClient.RetryMaxDelay = retryMaxDelay
	apiClient.RetryExponent = retryExponent
	apiClient.RetryMaxElapsedTime = retryMaxElapsedTime
	apiClient.RetryConnectionErrors = retryConnectionErrors
	apiClient.RetryStatuses = append([]string(nil), retryStatuses...)
	apiClient.UserAgent = userAgent
	apiClient.UploadFilename = uploadFilename
	apiClient.UploadContentType = uploadContentType
	return nil
}

// This SDK operation explicitly supports an anonymous authentication-skipping
// request. All other commands retain the normal configured-credential gate.
func sdkAnonymousRequest(cmd *cobra.Command) bool {
	if cmd == nil || cmd.Annotations["syllable.sdk.operation"] != "users_send_email" {
		return false
	}
	skip, err := cmd.Flags().GetBool("skip-auth")
	return err == nil && skip
}

func validateTransportOptions() error {
	if requestTimeout < 0 || retries < 0 || retryDelay < 0 || retryMaxDelay < 0 || retryMaxElapsedTime < 0 || retryExponent < 0 || math.IsNaN(retryExponent) || math.IsInf(retryExponent, 0) {
		return errors.New("request timeout, retry counts, delays, elapsed time, and exponent must be non-negative")
	}
	for _, status := range retryStatuses {
		if len(status) == 3 && status[0] >= '1' && status[0] <= '5' && strings.EqualFold(status[1:], "xx") {
			continue
		}
		code, err := strconv.Atoi(status)
		if err != nil || len(status) != 3 || code < 100 || code > 599 {
			return fmt.Errorf("invalid --retry-statuses value %q: use HTTP status codes or ranges such as 429,5xx", status)
		}
	}
	if uploadContentType != "" {
		if _, _, err := mime.ParseMediaType(uploadContentType); err != nil {
			return fmt.Errorf("invalid --upload-content-type: %w", err)
		}
	}
	return nil
}

// warnIfInsecureBaseURL prints a stderr warning when the API would be reached
// over plaintext http on a non-loopback host, since the API key travels in the
// request headers (#125). Loopback dev servers are exempt.
func warnIfInsecureBaseURL(rawURL string) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "https" {
		return
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1", "":
		return
	}
	fmt.Fprintf(os.Stderr, "warning: base URL %q is not https — your API key will be sent in plaintext\n", rawURL)
}

// resolveAPIKey determines the API key to use from config.
// Priority: orgs.<org>.envs.<env>.api_key > orgs.<org>.api_key
// Org is taken from --org flag or default_org in config. It returns "" with a
// nil error when nothing is configured, so the caller can render a single
// "not configured" message; config problems (unknown org, missing key) are
// returned as errors that flow through the normal --output json error path (#128).
func resolveAPIKey() (string, error) {
	// Non-interactive auth: an explicit key in the environment takes priority,
	// so the CLI works in CI and automation without a ~/.syllable/config.yaml.
	if k := os.Getenv("SYLLABLE_API_KEY"); k != "" {
		return k, nil
	}

	org := currentOrg()
	if org == "" {
		return "", nil
	}

	orgs := viper.GetStringMap("orgs")
	orgData, ok := orgs[org]
	if !ok {
		if same := orgsCalled(org); len(same) > 1 {
			return "", fmt.Errorf("%q is another name for more than one org (%s). Use the org's own name, or change its other names in `syllable setup`", org, strings.Join(same, ", "))
		}
		return "", fmt.Errorf("org %q not found in ~/.syllable/config.yaml. Run `syllable setup` to add it, or to make it another name for an org you have", org)
	}
	orgMap, ok := orgData.(map[string]interface{})
	if !ok {
		return "", fmt.Errorf("invalid config for org %q in ~/.syllable/config.yaml", org)
	}

	// env-specific key: orgs.<org>.envs.<env>.api_key
	if env := resolveEnvName(); env != "" {
		if envs, ok := orgMap["envs"].(map[string]interface{}); ok {
			if envData, ok := envs[env].(map[string]interface{}); ok {
				if k, _ := envData["api_key"].(string); k != "" {
					return k, nil
				}
			}
		}
	}

	// org-level key
	k, _ := orgMap["api_key"].(string)
	if k == "" {
		// If the org has per-env keys but no env was specified, give a targeted error.
		if envs, ok := orgMap["envs"].(map[string]interface{}); ok && len(envs) > 0 {
			names := make([]string, 0, len(envs))
			for e := range envs {
				names = append(names, e)
			}
			sort.Strings(names)
			return "", fmt.Errorf("org %q has per-environment keys (%s) but no environment was specified — use --env <name>, SYLLABLE_ENV, or set default_env in `syllable setup`", org, strings.Join(names, ", "))
		}
		return "", fmt.Errorf("no api_key found for org %q — run `syllable setup` to configure it", org)
	}
	return k, nil
}

// resolveEnvName returns the active environment name from --env flag, SYLLABLE_ENV,
// or default_env in config (in that priority order). Viper lowercases the names in
// config, so capitals don't matter here either.
func resolveEnvName() string {
	env := viper.GetString("env")
	if env == "" {
		env = viper.GetString("default_env")
	}
	return strings.ToLower(env)
}

// printEnvOverride tells status and envs readers that SYLLABLE_ENV, not the
// default env printed above it, selects the environment for their commands. It
// prints nothing when --env is given, because the flag outranks the variable.
func printEnvOverride() {
	if rootCmd.PersistentFlags().Changed("env") {
		return
	}
	if env := os.Getenv("SYLLABLE_ENV"); env != "" {
		fmt.Printf("SYLLABLE_ENV: %s (overrides the default env)\n", env)
	}
}

// resolveBaseURL determines the base URL from config.
// Priority: --env config lookup > --env builtin alias (prod) > https://api.syllable.cloud
func resolveBaseURL() (string, error) {
	env := resolveEnvName()
	if env != "" {
		// Check config-defined environments first
		environments := viper.GetStringMap("environments")
		if envData, ok := environments[env]; ok {
			if envMap, ok := envData.(map[string]interface{}); ok {
				if u, _ := envMap["base_url"].(string); u != "" {
					return u, nil
				}
			}
		}
		// Built-in alias: prod
		if env == "prod" {
			return "https://api.syllable.cloud", nil
		}
		// Unknown env — surface a clear error through the normal error path.
		return "", fmt.Errorf("environment %q not found in ~/.syllable/config.yaml — add it with `syllable setup`", env)
	}

	return "https://api.syllable.cloud", nil
}

func getOutputFmt() string {
	return viper.GetString("output")
}

// validateOutputFmt rejects --output values other than table or json, so a typo
// like `-o jsno` fails loudly instead of silently rendering a table into a
// script that expected JSON (#119).
func validateOutputFmt() error {
	switch getOutputFmt() {
	case "", "table", "json":
		return nil
	default:
		return fmt.Errorf("invalid --output %q: must be \"table\" or \"json\"", getOutputFmt())
	}
}

// readFile reads a file by path, or reads from stdin if path is "-".
func readFile(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(path)
}

// ensureBodyIdentifier reconciles an update command's positional identifier
// with its --file body. The platform's collection-style PUT endpoints (e.g.
// PUT /api/v1/agents/) route by an identifier field inside the body, not the
// URL — without this guard the positional arg is accepted but ignored, and the
// body's value silently decides which resource gets updated (#68).
//
// When the body lacks key, the positional value is injected (as a JSON number
// when numeric is true). When the body carries a conflicting value, the update
// is refused rather than guessing which resource the user meant.
func ensureBodyIdentifier(body interface{}, key, positional string, numeric bool) error {
	m, ok := body.(map[string]interface{})
	if !ok {
		// Non-object bodies cannot carry the identifier; let the API validate.
		return nil
	}
	if existing, ok := m[key]; ok && existing != nil {
		if !identifierMatches(existing, positional) {
			return fmt.Errorf("positional argument %q conflicts with %s=%v in the request body — make them match or drop %s from the body", positional, key, existing, key)
		}
		return nil
	}
	if numeric {
		n, err := strconv.ParseInt(positional, 10, 64)
		if err != nil {
			return fmt.Errorf("expected a numeric identifier, got %q", positional)
		}
		m[key] = n
		return nil
	}
	m[key] = positional
	return nil
}

// parseIDFlag converts a string flag whose value the API expects as a JSON
// integer. Inline create bodies historically sent these as strings, which only
// worked while the backend coerced them; sending the right type also yields a
// clearer error than a server-side 422 (#116).
func parseIDFlag(flagName, value string) (int64, error) {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("--%s must be a whole number, got %q", flagName, value)
	}
	return n, nil
}

// confirmDelete prompts for confirmation before a destructive command runs (#118).
// It returns nil — proceed without prompting — when --yes is set or --dry-run is
// in effect (dry-run never executes the call). When stdin is not a terminal and
// --yes was not passed, it refuses with an actionable error so scripts can't
// delete by accident; otherwise it asks for y/N on stderr and reads the answer
// from stdin. The target shown is derived from the command path and positional
// args, e.g. "syllable agents delete 42".
func confirmDelete(cmd *cobra.Command, args []string) error {
	return confirmAction(cmd, args, "This is destructive and cannot be undone.")
}

// confirmAction is confirmDelete with the prompt's warning supplied by the
// caller, for commands that change state without deleting anything.
func confirmAction(cmd *cobra.Command, args []string, warning string) error {
	if assumeYes || dryRun {
		return nil
	}
	target := cmd.CommandPath()
	if len(args) > 0 {
		target += " " + strings.Join(args, " ")
	}
	if !isStdinTTY() {
		return fmt.Errorf("refusing to run %q without confirmation; pass --yes to confirm non-interactively", target)
	}
	fmt.Fprintf(os.Stderr, "About to run: %s\nTarget: %s\n%s Continue? [y/N]: ", target, confirmTarget(), warning)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	default:
		return fmt.Errorf("aborted")
	}
}

// confirmTarget names the org and environment a confirmed command will run
// against, and where the environment came from, so an exported SYLLABLE_ENV or
// a default_env can't send a delete somewhere the user didn't expect.
func confirmTarget() string {
	return describeTarget(currentOrg(), os.Getenv("SYLLABLE_API_KEY") != "", resolveEnvName(),
		rootCmd.PersistentFlags().Changed("env"), os.Getenv("SYLLABLE_ENV") != "")
}

// currentOrg returns the org from --org, or else default_org in config. Either
// can be one of the org's other names; the answer is its name in config.
func currentOrg() string {
	name := viper.GetString("org")
	if name == "" {
		name = viper.GetString("default_org")
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if orgs := orgsCalled(name); len(orgs) == 1 {
		return orgs[0]
	}
	return name
}

// orgsCalled returns the orgs in config that a name can mean: the one with that
// name, or else every one that has it among its other names.
func orgsCalled(name string) []string {
	orgs := viper.GetStringMap("orgs")
	if _, ok := orgs[name]; ok {
		return []string{name}
	}
	var found []string
	for org, data := range orgs {
		for _, other := range otherOrgNames(data) {
			if strings.EqualFold(other, name) {
				found = append(found, org)
				break
			}
		}
	}
	sort.Strings(found)
	return found
}

// otherOrgNames returns the extra names in an org's config entry.
func otherOrgNames(org interface{}) []string {
	entry, _ := org.(map[string]interface{})
	list, _ := entry["aliases"].([]interface{})
	names := make([]string, 0, len(list))
	for _, name := range list {
		names = append(names, fmt.Sprint(name))
	}
	return names
}

// describeTarget formats confirmTarget's line. The environment's source
// follows resolveEnvName's order: --env, then SYLLABLE_ENV, then default_env,
// then the built-in prod.
func describeTarget(org string, keyFromEnv bool, env string, envFlag, envVar bool) string {
	switch {
	case keyFromEnv:
		org = "the one SYLLABLE_API_KEY belongs to"
	case org == "":
		org = "none set"
	}
	source := "default_env"
	switch {
	case envFlag:
		source = "--env"
	case envVar:
		source = "SYLLABLE_ENV"
	case env == "":
		env, source = "prod", "built-in default"
	}
	return fmt.Sprintf("org %s, env %s (from %s)", org, env, source)
}

// isStdinTTY reports whether stdin is connected to a terminal (vs a pipe/file),
// used to decide whether an interactive confirmation prompt is possible.
func isStdinTTY() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// statusLine shows what a slow command is doing, on one line that updates in
// place. An empty text clears it, which a command does before it prints its
// output. It stays silent in scripts and with --debug.
func statusLine(text string) {
	if isStderrTTY() && !debugMode {
		fmt.Fprint(os.Stderr, "\r\033[K"+text)
	}
}

// isStderrTTY reports whether stderr is a terminal, where a progress line helps.
func isStderrTTY() bool {
	fi, err := os.Stderr.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// identifierMatches compares a JSON body value against a positional CLI string.
func identifierMatches(existing interface{}, positional string) bool {
	switch v := existing.(type) {
	case string:
		return v == positional
	case float64: // encoding/json decodes JSON numbers to float64
		p, err := strconv.ParseFloat(positional, 64)
		return err == nil && p == v
	case json.Number:
		want, err := strconv.ParseInt(positional, 10, 64)
		got, ok := requestInteger(v)
		return err == nil && ok && got == want
	}
	return false
}

// printTable prints a table, applying --fields column filtering if set.
func printTable(headers []string, rows [][]string) {
	if fieldsFlag != "" {
		fields := strings.Split(fieldsFlag, ",")
		var unknown []string
		headers, rows, unknown = output.FilterColumns(headers, rows, fields)
		if len(unknown) > 0 {
			fmt.Fprintf(os.Stderr, "warning: unknown --fields column(s): %s\n", strings.Join(unknown, ", "))
		}
	}
	output.PrintTable(headers, rows)
}
