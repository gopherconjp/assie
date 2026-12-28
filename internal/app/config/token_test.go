package config

import (
	"os"
	"strings"
	"testing"
)

func TestTakeDiscordToken(t *testing.T) {
	const name = "ASSIE_TEST_TOKEN"
	t.Setenv(name, "dummy")
	if token, err := TakeDiscordToken(name); err != nil || token != "dummy" {
		t.Errorf("token=%q err=%v", token, err)
	}
	if v, set := os.LookupEnv(name); set {
		t.Errorf("left %q", v)
	}
	if token, err := TakeDiscordToken(name); err == nil || !strings.Contains(err.Error(), name) || token != "" {
		t.Errorf("token=%q err=%v", token, err)
	}
}

func TestTakeServiceToken(t *testing.T) {
	t.Setenv(WatchClientIDEnv, "id")
	t.Setenv(WatchClientSecretEnv, "secret")
	id, secret, err := TakeServiceToken()
	if err != nil || id != "id" || secret != "secret" {
		t.Errorf("id=%q secret=%q err=%v", id, secret, err)
	}
	for _, name := range []string{WatchClientIDEnv, WatchClientSecretEnv} {
		if v, set := os.LookupEnv(name); set {
			t.Errorf("%s=%q", name, v)
		}
	}
}
