package supervisor

import (
	"errors"
	"io/fs"
	"os"
	"time"
)

const (
	previousSuffix = ".previous"
	restoredState  = "state.json を読めないので、入れ替える前の控えに戻しました。そのあとに届いた DM や動いたルーティンを、もう一度動かすことがあります"
)

func Swapping(state string) bool {
	_, err := os.Stat(state + previousSuffix)
	return err == nil
}

func (r *run) keepState() error {
	kept := r.State + previousSuffix
	info, err := os.Stat(r.State)
	if errors.Is(err, fs.ErrNotExist) {
		return os.RemoveAll(kept)
	}
	if err != nil {
		return err
	}
	body, err := os.ReadFile(r.State)
	if err != nil {
		return err
	}
	tmp := kept + ".tmp"
	if err := errors.Join(os.WriteFile(tmp, body, 0o600), os.Chmod(tmp, info.Mode().Perm())); err != nil {
		return errors.Join(err, os.RemoveAll(tmp))
	}
	return os.Rename(tmp, kept)
}

func (r *run) restoreState() bool {
	err := os.Rename(r.State+previousSuffix, r.State)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			r.Log.Error("restore state.json", "err", err)
		}
		return false
	}
	reason := restoredState
	if r.deploy != nil && r.deploy.Error != "" {
		reason = r.deploy.Error + "。" + reason
	}
	r.Log.Warn("restored state.json from before the swap", "reason", reason)
	r.deploy = &Deploy{State: Failed, At: time.Now(), Error: reason}
	return true
}

func (r *run) dropState() {
	for _, path := range []string{r.State + previousSuffix, r.State + previousSuffix + ".tmp"} {
		if err := os.RemoveAll(path); err != nil {
			r.Log.Warn("remove the copy of state.json", "err", err)
		}
	}
}
