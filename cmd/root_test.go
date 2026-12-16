package cmd

import (
	"bytes"
	"strings"
	"testing"
)

func TestExecuteRouting(t *testing.T) {
	var output bytes.Buffer
	rootCmd.SetOut(&output)
	original := runTitle
	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetArgs(nil)
		runTitle = original
	})

	for _, tt := range []struct {
		name       string
		args       []string
		wantOutput string
		wantTitle  string
	}{
		{"welcome", nil, "Run 'kamui help' for all flags and examples.", ""},
		{"help", []string{"help"}, rootCmd.Long, ""},
		{"play help", []string{"help", "play"}, playCmd.Long, ""},
		{"long flag", []string{"--help"}, rootCmd.Long, ""},
		{"short flag", []string{"-h"}, rootCmd.Long, ""},
		{"title", []string{"example", "title"}, "", "example title"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			output.Reset()
			var title string
			runTitle = func(query string) error {
				title = query
				return nil
			}
			if err := execute(tt.args); err != nil {
				t.Fatal(err)
			}
			if title != tt.wantTitle {
				t.Errorf("searched for %q, want %q", title, tt.wantTitle)
			}
			got := output.String()
			if tt.wantTitle != "" && got != "" {
				t.Errorf("unexpected output for title: %q", got)
			} else if !strings.Contains(got, tt.wantOutput) {
				t.Errorf("missing %q in %q", tt.wantOutput, got)
			}
		})
	}
}
