package cmd

import "testing"

func TestDescribeTarget(t *testing.T) {
	cases := []struct {
		name            string
		org             string
		keyFromEnv      bool
		env             string
		envFlag, envVar bool
		want            string
	}{
		{"flag wins", "acme", false, "staging", true, true, "org acme, env staging (from --env)"},
		{"SYLLABLE_ENV", "acme", false, "dev", false, true, "org acme, env dev (from SYLLABLE_ENV)"},
		{"default_env", "acme", false, "staging", false, false, "org acme, env staging (from default_env)"},
		{"built-in prod", "acme", false, "", false, false, "org acme, env prod (from built-in default)"},
		{"key from environment", "acme", true, "", false, false, "org the one SYLLABLE_API_KEY belongs to, env prod (from built-in default)"},
		{"no org", "", false, "dev", false, true, "org none set, env dev (from SYLLABLE_ENV)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := describeTarget(tc.org, tc.keyFromEnv, tc.env, tc.envFlag, tc.envVar); got != tc.want {
				t.Errorf("describeTarget() = %q, want %q", got, tc.want)
			}
		})
	}
}
