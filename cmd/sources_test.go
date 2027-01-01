package cmd

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
)

func setupSourcesTest(t *testing.T) {
	t.Helper()
	oldLoader := loadVideoSources
	oldSection, oldStarred := sourcesSection, sourcesStarred
	oldMax, oldJSON := sourcesMax, sourcesJSON
	t.Cleanup(func() {
		loadVideoSources = oldLoader
		sourcesSection, sourcesStarred = oldSection, oldStarred
		sourcesMax, sourcesJSON = oldMax, oldJSON
	})

	sourcesSection, sourcesStarred = "", false
	sourcesMax, sourcesJSON = 0, false
	loadVideoSources = func() ([]fmhy.Source, error) {
		return []fmhy.Source{
			{Name: "Zeta", URL: "https://zeta.example/?a=1&b=2", Path: []string{"Streaming Sites", "Multi-Server"}, Starred: true},
			{Name: "Alpha", URL: "https://alpha.example/", Path: []string{"Streaming Sites", "Multi-Server"}},
			{Name: "Beta", URL: "https://beta.example/", Path: []string{"Live TV"}},
		}, nil
	}
}

func TestSourcesJSON(t *testing.T) {
	zeta := map[string]any{"section": "Streaming Sites / Multi-Server", "name": "Zeta", "url": "https://zeta.example/?a=1&b=2", "starred": true}
	alpha := map[string]any{"section": "Streaming Sites / Multi-Server", "name": "Alpha", "url": "https://alpha.example/", "starred": false}
	beta := map[string]any{"section": "Live TV", "name": "Beta", "url": "https://beta.example/", "starred": false}

	cases := []struct {
		name       string
		setup      func()
		want       []map[string]any
		wantStderr string
	}{
		{"all in catalogue order", func() {}, []map[string]any{zeta, alpha, beta}, "\n3 sources\n"},
		{"section", func() { sourcesSection = "live" }, []map[string]any{beta}, "\n1 sources\n"},
		{"starred", func() { sourcesStarred = true }, []map[string]any{zeta}, "\n1 sources\n"},
		{"max", func() { sourcesMax = 2 }, []map[string]any{zeta, alpha}, "\n2 sources\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupSourcesTest(t)
			sourcesJSON = true
			tc.setup()

			stdout, stderr, err := captureOutput(t, func() error { return runSources(sourcesCmd, nil) })
			if err != nil {
				t.Fatal(err)
			}
			var got []map[string]any
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("stdout is not a JSON array: %v\n%s", err, stdout)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("JSON = %v, want %v", got, tc.want)
			}
			if stderr != tc.wantStderr {
				t.Errorf("stderr = %q, want %q", stderr, tc.wantStderr)
			}
		})
	}
}

func TestSourcesJSONNoMatch(t *testing.T) {
	setupSourcesTest(t)
	sourcesJSON = true
	sourcesSection = "no such section"
	stdout, _, err := captureOutput(t, func() error { return runSources(sourcesCmd, nil) })
	if err == nil || err.Error() != "no sources matched" {
		t.Errorf("error = %v, want no sources matched", err)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
}

func TestSourcesPlainOutput(t *testing.T) {
	setupSourcesTest(t)
	stdout, stderr, err := captureOutput(t, func() error { return runSources(sourcesCmd, nil) })
	if err != nil {
		t.Fatal(err)
	}
	want := "STREAMING SITES / MULTI-SERVER\n" +
		"  ★  Zeta   https://zeta.example/?a=1&b=2\n" +
		"     Alpha  https://alpha.example/\n" +
		"\n" +
		"LIVE TV\n" +
		"     Beta  https://beta.example/\n"
	if stdout != want {
		t.Errorf("plain output = %q, want %q", stdout, want)
	}
	if stderr != "\n3 sources\n" {
		t.Errorf("stderr = %q", stderr)
	}
}
