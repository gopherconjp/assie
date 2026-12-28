package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadEnvFile(t *testing.T) {
	t.Setenv("DA_TEST_NEW", "")
	if err := os.Unsetenv("DA_TEST_NEW"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DA_TEST_SET", "already")
	if err := LoadEnvFile(write(t, "DA_TEST_NEW=new\nDA_TEST_SET=fromfile\n")); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"DA_TEST_NEW": "new", "DA_TEST_SET": "already"} {
		if got := os.Getenv(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	for body, want := range map[string]string{"# comment\nDA_TEST_NUL=a\x00b\n": ":2: ", "NOEQUALS\n": ":1: "} {
		if err := LoadEnvFile(write(t, body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err=%v", body, err)
		}
	}
}

func Test_readEnvFile(t *testing.T) {
	t.Parallel()
	t.Run("entries", func(t *testing.T) {
		t.Parallel()
		got, err := readEnvFile(write(t, "# comment\n\nA=plain\nexport B=\"quoted value\"\nC='x=y'\n"))
		if err != nil {
			t.Fatal(err)
		}
		if want := []envEntry{{3, "A", "plain"}, {4, "B", "quoted value"}, {5, "C", "x=y"}}; !slices.Equal(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
	})

	t.Run("missing file", func(t *testing.T) {
		t.Parallel()
		if got, err := readEnvFile(filepath.Join(t.TempDir(), "none")); err != nil || len(got) != 0 {
			t.Errorf("got %+v err=%v", got, err)
		}
	})

	t.Run("quotes", func(t *testing.T) {
		t.Parallel()
		for raw, want := range map[string]string{`"a b"`: "a b", `'a b'`: "a b", `""`: "", `"`: `"`, `"a'`: `"a'`, `a"`: `a"`, `"a`: `"a`, `xax`: "xax"} {
			got, err := readEnvFile(write(t, " Q = "+raw+" \n"))
			if err != nil || !slices.Equal(got, []envEntry{{1, "Q", want}}) {
				t.Errorf("%s: got %+v err=%v, want %q", raw, got, err, want)
			}
		}
	})

	t.Run("errors name the line", func(t *testing.T) {
		t.Parallel()
		for _, body := range []string{"# c\n\n=v\n", "# c\n\nNOEQUALS\n"} {
			if _, err := readEnvFile(write(t, body)); err == nil || !strings.Contains(err.Error(), ":3:") {
				t.Errorf("%q: %v", body, err)
			}
		}
		if _, err := readEnvFile(t.TempDir()); err == nil {
			t.Error("want error for a directory")
		}
	})
}
