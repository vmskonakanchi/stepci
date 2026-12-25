package workflow

import (
	"reflect"
	"testing"
)

func TestParseGitHubOutput(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want map[string]string
	}{
		{"empty", "", map[string]string{}},
		{"single line", "version=1.2.3\n", map[string]string{"version": "1.2.3"}},
		{"value contains equals", "token=abc==\nurl=https://x.io/?a=1&b=2\n", map[string]string{
			"token": "abc==",
			"url":   "https://x.io/?a=1&b=2",
		}},
		{"empty value", "empty=\n", map[string]string{"empty": ""}},
		{"blank lines and CRLF", "\r\na=1\r\n\r\nb=2\r\n", map[string]string{"a": "1", "b": "2"}},
		{"heredoc", "notes<<EOF\nline 1\nline 2\nEOF\n", map[string]string{"notes": "line 1\nline 2"}},
		{"heredoc CRLF", "notes<<EOF\r\nline 1\r\nline 2\r\nEOF\r\n", map[string]string{"notes": "line 1\nline 2"}},
		{"heredoc keeps blank lines", "n<<EOF\na\n\nb\nEOF\n", map[string]string{"n": "a\n\nb"}},
		{
			"delimiter as substring of a value line",
			"body<<EOF\nEOF is the delimiter\nnot EOF\nEOFX\nEOF\nafter=1\n",
			map[string]string{"body": "EOF is the delimiter\nnot EOF\nEOFX", "after": "1"},
		},
		{"heredoc value containing equals", "cfg<<D\na=b\nD\n", map[string]string{"cfg": "a=b"}},
		{"equals before heredoc marker is a plain assignment", "a=b<<c\n", map[string]string{"a": "b<<c"}},
		{"last write wins", "k=1\nk=2\nm<<E\nx\nE\nm=y\n", map[string]string{"k": "2", "m": "y"}},
		{"heredoc then single line", "a<<E\n1\nE\nb=2\n", map[string]string{"a": "1", "b": "2"}},
		{"unterminated heredoc is discarded", "ok=1\nbad<<EOF\nnever closed\n", map[string]string{"ok": "1"}},
		{"no trailing newline", "a=1", map[string]string{"a": "1"}},
		{"lines without a separator are ignored", "garbage\n=novalue\nb=2\n", map[string]string{"b": "2"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseGitHubOutput([]byte(tc.in))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ParseGitHubOutput(%q)\n got: %#v\nwant: %#v", tc.in, got, tc.want)
			}
		})
	}
}

func TestStepOutputsSetClearGet(t *testing.T) {
	s := make(StepOutputs)
	src := map[string]string{"a": "1"}
	s.Set("build", src)
	src["a"] = "mutated"
	if got := s.Get("build", "a"); got != "1" {
		t.Fatalf("Set must copy its input, got %q", got)
	}
	if got := s.Get("build", "missing"); got != "" {
		t.Fatalf("unset key should be empty, got %q", got)
	}
	s.Set("", map[string]string{"x": "y"})
	if len(s) != 1 {
		t.Fatalf("empty id must be ignored, got %#v", s)
	}
	s.Clear("build")
	if got := s.Get("build", "a"); got != "" {
		t.Fatalf("expected cleared output, got %q", got)
	}
	if s.Snapshot("build") != nil {
		t.Fatal("expected nil snapshot after Clear")
	}
}

func TestSubstituteStepOutputs(t *testing.T) {
	v := Vars{
		Env:       map[string]string{"NAME": "env-val"},
		Secrets:   map[string]string{"TOK": "s3cret"},
		Workspace: "/ws",
		Steps: StepOutputs{
			"build-1": {"ver": "1.2.3", "dotted.key": "dot"},
		},
	}
	tests := map[string]string{
		"v=${{ steps.build-1.outputs.ver }}":                         "v=1.2.3",
		"v=${{steps.build-1.outputs.ver}}":                           "v=1.2.3",
		"${{ steps.build-1.outputs.dotted.key }}":                    "dot",
		"${{ steps.build-1.outputs.nope }}":                          "",
		"${{ steps.unknown.outputs.ver }}":                           "",
		"${{ steps.build-1.outcome }}":                               "${{ steps.build-1.outcome }}",
		"${{ env.NAME }} ${{ secrets.TOK }} ${{ github.workspace }}": "env-val s3cret /ws",
		"${{ matrix.os }}":                                           "${{ matrix.os }}",
	}
	for in, want := range tests {
		if got := v.Substitute(in); got != want {
			t.Errorf("Substitute(%q) = %q, want %q", in, got, want)
		}
	}
	// A nil Steps map must not panic.
	if got := (Vars{}).Substitute("${{ steps.a.outputs.b }}"); got != "" {
		t.Fatalf("nil steps should resolve to empty, got %q", got)
	}
}

func TestEffectiveWorkingDirExpand(t *testing.T) {
	step := &Step{WorkingDirectory: "${{ steps.a.outputs.dir }}"}
	expand := Vars{Steps: StepOutputs{"a": {"dir": "pkg/api"}}}.Substitute
	if got := EffectiveWorkingDirExpand(nil, nil, step, "/ws", expand); got != "/ws/pkg/api" {
		t.Fatalf("got %q", got)
	}
	expandAbs := Vars{Steps: StepOutputs{"a": {"dir": "/opt/x"}}}.Substitute
	if got := EffectiveWorkingDirExpand(nil, nil, step, "/ws", expandAbs); got != "/opt/x" {
		t.Fatalf("absolute output should win, got %q", got)
	}
	if got := EffectiveWorkingDirExpand(nil, nil, step, "/ws", Vars{}.Substitute); got != "/ws" {
		t.Fatalf("empty expansion should fall back to workspace, got %q", got)
	}
}
