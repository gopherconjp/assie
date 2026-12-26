package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

//nolint:paralleltest
func TestLoadEnvFile(t *testing.T) {
	t.Run("values", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "env")
		body := "# comment\n\nDA_TEST_A=plain\nexport DA_TEST_B=\"quoted value\"\nDA_TEST_C='x=y'\nDA_TEST_SET=fromfile\n"
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"DA_TEST_A", "DA_TEST_B", "DA_TEST_C"} {
			t.Setenv(k, "")
			if err := os.Unsetenv(k); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("DA_TEST_SET", "already")
		if err := LoadEnvFile(p); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"DA_TEST_A": "plain", "DA_TEST_B": "quoted value", "DA_TEST_C": "x=y", "DA_TEST_SET": "already"}
		for k, v := range want {
			if got := os.Getenv(k); got != v {
				t.Errorf("%s = %q, want %q", k, got, v)
			}
		}
	})

	t.Run("missing file", func(t *testing.T) {
		if err := LoadEnvFile(filepath.Join(t.TempDir(), "none")); err != nil {
			t.Errorf("missing file: %v", err)
		}
	})

	t.Run("invalid file", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "env")
		if err := os.WriteFile(p, []byte("NOEQUALS\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := LoadEnvFile(p); err == nil {
			t.Error("want error")
		}
	})

	t.Run("value that cannot be set", func(t *testing.T) {
		if err := LoadEnvFile(write(t, "# comment\nDA_TEST_NUL=a\x00b\n")); err == nil || !strings.Contains(err.Error(), ":2: ") {
			t.Errorf("err=%v", err)
		}
	})

	t.Run("quotes", func(t *testing.T) {
		cases := map[string]string{
			`"a b"`: "a b",
			`'a b'`: "a b",
			`""`:    "",
			`"`:     `"`,
			`"a'`:   `"a'`,
			`a"`:    `a"`,
			`"a`:    `"a`,
			`xax`:   "xax",
		}
		for raw, want := range cases {
			t.Setenv("DA_TEST_Q", "")
			if err := os.Unsetenv("DA_TEST_Q"); err != nil {
				t.Fatal(err)
			}
			if err := LoadEnvFile(write(t, " DA_TEST_Q = "+raw+" \n")); err != nil {
				t.Fatal(err)
			}
			if got := os.Getenv("DA_TEST_Q"); got != want {
				t.Errorf("%s: got %q want %q", raw, got, want)
			}
		}
	})

	t.Run("errors name the line", func(t *testing.T) {
		for _, body := range []string{"# c\n\n=v\n", "# c\n\nNOEQUALS\n"} {
			if err := LoadEnvFile(write(t, body)); err == nil || !strings.Contains(err.Error(), ":3:") {
				t.Errorf("%q: %v", body, err)
			}
		}
		if err := LoadEnvFile(t.TempDir()); err == nil {
			t.Error("want error for a directory")
		}
	})
}
