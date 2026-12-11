package remotepath

import "testing"

func TestIsWindowsPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{`C:\code\app`, true},
		{`d:/code/app`, true},
		{`C:`, true},
		{`\\server\share\repo`, true},
		{`rel\path`, true},
		{`/Users/dev/work/app`, false},
		{`relative/path`, false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsWindowsPath(tc.path); got != tc.want {
			t.Errorf("IsWindowsPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestNormalizeSep(t *testing.T) {
	cases := []struct {
		path, sep, want string
	}{
		{`C:/code/app`, `\`, `C:\code\app`},
		{`C:\code\app`, `/`, `C:/code/app`},
		{`/Users/dev\app`, `/`, `/Users/dev/app`},
		{`a/b\c`, "", `a/b\c`},
	}
	for _, tc := range cases {
		if got := NormalizeSep(tc.path, tc.sep); got != tc.want {
			t.Errorf("NormalizeSep(%q, %q) = %q, want %q", tc.path, tc.sep, got, tc.want)
		}
	}
}

func TestBase(t *testing.T) {
	cases := []struct {
		path, want string
	}{
		{"", "."},
		{"/", "/"},
		{"///", "/"},
		{`\`, `\`},
		{`\\\`, `\`},
		{`C:\`, `C:\`},
		{`C:\\`, `C:\`},
		{`C:/`, `C:/`},
		{`C:`, `C:`},
		{`C:app`, `app`},
		{`C:\code\app`, "app"},
		{`C:\code\app\`, "app"},
		{`C:/code/app/`, "app"},
		{`/Users/dev/work/app`, "app"},
		{`/Users/dev/work/app/`, "app"},
		{`\\server\share\repo\`, "repo"},
		{`\\server\share`, "share"},
		{"app", "app"},
	}
	for _, tc := range cases {
		if got := Base(tc.path); got != tc.want {
			t.Errorf("Base(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestDir(t *testing.T) {
	cases := []struct {
		path, want string
	}{
		{"", "."},
		{"/", "/"},
		{"///", "/"},
		{`\`, `\`},
		{`C:\`, `C:\`},
		{`C:\\`, `C:\`},
		{`C:/`, `C:/`},
		{`C:`, `C:.`},
		{`C:app`, `C:.`},
		{`C:\app`, `C:\`},
		{`C:/app`, `C:/`},
		{`C:\code\app`, `C:\code`},
		{`C:\code\app\`, `C:\code`},
		{`/app`, "/"},
		{`/Users/dev/work/app`, "/Users/dev/work"},
		{`/Users/dev/work/app/`, "/Users/dev/work"},
		{`\\server\share\repo`, `\\server\share`},
		{"app", "."},
		{"a/b", "a"},
	}
	for _, tc := range cases {
		if got := Dir(tc.path); got != tc.want {
			t.Errorf("Dir(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestJoin(t *testing.T) {
	cases := []struct {
		sep, base, rel, want string
	}{
		{"/", "/Users/dev", "app", "/Users/dev/app"},
		{"/", "/Users/dev/", "app/sub", "/Users/dev/app/sub"},
		{"/", "/", "app", "/app"},
		{"/", "/work/repo", "../repo-wt", "/work/repo-wt"},
		{`\`, `C:\code`, `app`, `C:\code\app`},
		{`\`, `C:\code\`, `app/sub`, `C:\code\app\sub`},
		{`\`, `C:\`, `app`, `C:\app`},
		{`\`, `C:\code\repo`, `..\repo-wt`, `C:\code\repo-wt`},
		{`\`, `C:`, `app`, `C:app`},
		{`\`, `\\server\share`, `repo\sub`, `\\server\share\repo\sub`},
		{`\`, `\\server\share\repo`, `..\other`, `\\server\share\other`},
		{"", `C:\code`, `app/sub`, `C:\code\app\sub`},
		{"", `/Users/dev`, `app`, `/Users/dev/app`},
		{"/", "", "a/b", "a/b"},
		{`\`, "", "a/b", `a\b`},
		{"/", "/Users/dev", "", "/Users/dev"},
		{"/", "", "", ""},
	}
	for _, tc := range cases {
		if got := Join(tc.sep, tc.base, tc.rel); got != tc.want {
			t.Errorf("Join(%q, %q, %q) = %q, want %q", tc.sep, tc.base, tc.rel, got, tc.want)
		}
	}
}
