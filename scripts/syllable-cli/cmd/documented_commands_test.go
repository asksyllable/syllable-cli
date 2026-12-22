package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var (
	// The start of a command in docs: a line, a pipe, $(...), or `code`.
	documentedCommand = regexp.MustCompile("(?:^|[|;&(`])\\s*(?:[A-Z_]+=\\S+ )*(?:\\./)?syllable ")
	// One word of a shell command. A pipe with no spaces is a choice (asc|desc).
	documentedWord = regexp.MustCompile("^\\s*((?:[^\\s'\"|;&<>()#\\\\`]|'[^']*'|\"(?:[^\"\\\\]|\\\\.)*\"|\\$\\((?:[^()]|\\([^()]*\\))*\\)|\\\\.|\\b\\\\?\\|\\w)+)")
	placeholder    = regexp.MustCompile(`<[^<>\s][^<>]*>|\.\.\.|…`)
)

// Every command in the docs and in --help must be one the CLI accepts: it
// exists, has those flags, and takes that many arguments. Nothing is run.
func TestDocumentedCommands(t *testing.T) {
	rootCmd.InitDefaultHelpCmd()
	rootCmd.InitDefaultCompletionCmd()
	rootCmd.InitDefaultVersionFlag()

	checked := 0
	check := func(where, text string) {
		text = strings.NewReplacer("\\\n", " ", "\\`", "`").Replace(text)
		for _, line := range strings.Split(text, "\n") {
			for _, start := range documentedCommand.FindAllStringIndex(line, -1) {
				command := line[start[1]:]
				if strings.HasPrefix(command, "is ") || strings.Contains(command, "<resource>") {
					continue // a sentence, or a pattern such as "syllable <resource> list"
				}
				checked++
				if err := checkDocumentedCommand(command, line[start[0]] == '`'); err != nil {
					t.Errorf("%s: syllable %s\n\t%v", where, command, err)
				}
			}
		}
	}

	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		check(cmd.CommandPath()+" --help", cmd.Long+"\n"+cmd.Example)
		for _, sub := range cmd.Commands() {
			walk(sub)
		}
	}
	walk(rootCmd)

	const repo = "../../.."
	docs := []string{repo + "/README.md", repo + "/AGENTS.md", repo + "/CLAUDE.md"}
	for _, pattern := range []string{"*.md", "references/*.md"} {
		found, err := filepath.Glob(repo + "/.claude/skills/syllable-cli/" + pattern)
		if err != nil || len(found) == 0 {
			t.Fatalf("no usage skill docs match %s: %v", pattern, err)
		}
		docs = append(docs, found...)
	}
	for _, path := range docs {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		check(strings.TrimPrefix(path, repo+"/"), string(text))
	}
	if checked < 900 {
		t.Errorf("found only %d commands to check", checked)
	}
}

// checkDocumentedCommand checks what follows "syllable ". Text can mention a
// command without its arguments, as in `syllable agents get`; an example can't.
func checkDocumentedCommand(command string, mention bool) error {
	command = placeholder.ReplaceAllString(command, "1")
	command = strings.NewReplacer("[", "", "]", "").Replace(command)
	var words []string
	for {
		word := documentedWord.FindStringSubmatchIndex(command)
		if word == nil {
			break
		}
		words = append(words, command[word[2]:word[3]])
		command = command[word[1]:]
	}
	if last := len(words) - 1; last >= 0 && words[last] == "2" && strings.HasPrefix(command, ">") {
		words = words[:last] // 2>/dev/null
	}

	cmd, rest, err := rootCmd.Find(words)
	if err != nil {
		return err
	}
	var args []string
	given := map[string]bool{}
	for i := 0; i < len(rest); i++ {
		name, _, hasValue := strings.Cut(strings.TrimLeft(rest[i], "-"), "=")
		if name == "" || !strings.HasPrefix(rest[i], "-") {
			args = append(args, rest[i])
			continue
		}
		flag := cmd.Flag(name)
		if len(name) == 1 {
			flag = cmd.Flags().ShorthandLookup(name)
		}
		if name == "help" || name == "h" {
			return nil
		}
		if flag == nil {
			return fmt.Errorf("no flag %s", rest[i])
		}
		given[flag.Name] = true
		if !hasValue && flag.NoOptDefVal == "" {
			i++ // its value
		}
	}
	switch {
	case mention && len(args) == 0:
		return nil
	case len(args) > 0 && !cmd.Runnable():
		return fmt.Errorf("no subcommand %q", args[0])
	case len(args) > 0 && cmd.Args == nil:
		return fmt.Errorf("takes no arguments, so it would ignore %q", args)
	}
	cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		if flag.Annotations[cobra.BashCompOneRequiredFlag] != nil && !given[flag.Name] {
			err = fmt.Errorf("needs --%s", flag.Name)
		}
	})
	if err != nil {
		return err
	}
	return cmd.ValidateArgs(args)
}
