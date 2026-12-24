package supervisor

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"time"
)

const (
	previousSuffix = ".previous"
	restoredState  = "state.json を読めないので、入れ替える前の控えに戻しました。そのあとに届いた DM を、もう一度動かすことがあります"
)

func (r *run) keepState() (err error) {
	kept := r.State + previousSuffix
	tmp := kept + ".tmp"
	src, err := os.Open(r.State)
	if errors.Is(err, fs.ErrNotExist) {
		return remove(kept)
	}
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	dst, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	if err := errors.Join(err, dst.Chmod(info.Mode().Perm()), dst.Close()); err != nil {
		return errors.Join(err, remove(tmp))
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
	if r.reload != nil && r.reload.Error != "" {
		reason = r.reload.Error + "。" + reason
	}
	r.Log.Warn("restored state.json from before the swap", "reason", reason)
	r.reload = &Reload{State: Failed, At: time.Now(), Error: reason}
	return true
}

func (r *run) dropState() {
	for _, path := range []string{r.State + previousSuffix, r.State + previousSuffix + ".tmp"} {
		if err := remove(path); err != nil {
			r.Log.Warn("remove the copy of state.json", "err", err)
		}
	}
}

func remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
