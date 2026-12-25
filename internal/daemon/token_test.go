package daemon

import (
	"os"
	"testing"

	"github.com/gopherconjp/assie/internal/config"
)

func TestServiceTokenIsNotLeftForChildProcesses(t *testing.T) {
	t.Setenv(config.WatchClientIDEnv, "id")
	t.Setenv(config.WatchClientSecretEnv, "secret")
	token, err := takeServiceToken()
	if err != nil || token.ID != "id" || token.Secret != "secret" {
		t.Errorf("token=%+v err=%v", token, err)
	}
	for _, name := range []string{config.WatchClientIDEnv, config.WatchClientSecretEnv} {
		if v, set := os.LookupEnv(name); set {
			t.Errorf("%s=%q", name, v)
		}
	}
}
