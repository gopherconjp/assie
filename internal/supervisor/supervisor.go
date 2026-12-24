package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

type Supervisor struct {
	Source  string
	Dir     string
	State   string
	Command func(bin string, deploy bool) *exec.Cmd
	Log     *slog.Logger
	Limits  Limits
}

type Limits struct {
	Prepare time.Duration
	Start   time.Duration
	Leave   time.Duration
	Settle  time.Duration
	Discard time.Duration
}

var DefaultLimits = Limits{Prepare: time.Minute, Start: 2 * time.Minute, Leave: time.Minute, Settle: time.Minute, Discard: 5 * time.Second}

type worker struct {
	bin     string
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	version string
	reason  string
	serving bool
	leave   bool
	leaving bool
	lost    bool
	limit   *time.Timer
	limits  int
}

type event struct {
	from    *worker
	said    message
	expired int
	exited  bool
	err     error
}

type run struct {
	*Supervisor
	events    chan event
	done      chan struct{}
	settled   <-chan time.Time
	stopping  bool
	current   *worker
	next      *worker
	preparing *worker
	previous  string
	deploy    *Deploy
}

func (s *Supervisor) Run(ctx context.Context) error {
	if err := os.RemoveAll(s.Dir); err != nil {
		return fmt.Errorf("clean %s: %w", s.Dir, err)
	}
	r := &run{Supervisor: s, events: make(chan event), done: make(chan struct{})}
	defer r.close()
	var err error
	if r.current, err = r.launchCopy(false); err != nil {
		return err
	}
	stop := ctx.Done()
	for {
		select {
		case <-stop:
			stop = nil
			r.stop()
		case <-r.settled:
			r.forgetPrevious()
		case e := <-r.events:
			switch {
			case e.exited:
				if ended, err := r.exited(e.from, e.err); ended {
					return err
				}
			case e.expired != 0:
				if e.expired == e.from.limits {
					e.from.reason = "時間内に終わりませんでした"
					e.from.kill()
				}
			default:
				r.heard(e.from, e.said)
			}
		}
	}
}

func (r *run) close() {
	close(r.done)
	r.next.kill()
	r.preparing.kill()
	if err := os.RemoveAll(r.Dir); err != nil {
		r.Log.Warn("clean worker copies", "err", err)
	}
}

func (r *run) stop() {
	r.stopping = true
	r.tell(r.current, message{Type: tellStop})
	r.end(r.next)
	r.end(r.preparing)
}

func (r *run) end(w *worker) {
	if w == nil {
		return
	}
	r.within(w, r.Limits.Discard)
	r.tell(w, message{Type: tellStop})
}

func (w *worker) kill() {
	if w != nil {
		_ = syscall.Kill(-w.cmd.Process.Pid, syscall.SIGKILL)
	}
}

func (r *run) launchCopy(deploy bool) (*worker, error) {
	bin, err := copyInto(r.Dir, r.Source)
	if err != nil {
		return nil, fmt.Errorf("copy the executable: %w", err)
	}
	w, err := r.launch(bin, deploy)
	if err != nil {
		r.remove(bin)
		return nil, err
	}
	return w, nil
}

func copyInto(dir, source string) (bin string, err error) {
	src, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer func() { _ = src.Close() }()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	sub, err := os.MkdirTemp(dir, "")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(sub)
		}
	}()
	bin = filepath.Join(sub, filepath.Base(source))
	dst, err := os.OpenFile(bin, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o700)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(dst, src)
	if err := errors.Join(err, dst.Close()); err != nil {
		return "", err
	}
	return bin, nil
}

func (r *run) remove(bin string) {
	if err := os.RemoveAll(filepath.Dir(bin)); err != nil {
		r.Log.Warn("remove a worker copy", "err", err)
	}
}

func (r *run) launch(bin string, deploy bool) (*worker, error) {
	w := &worker{bin: bin, cmd: r.Command(bin, deploy)}
	w.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var err error
	if w.stdin, err = w.cmd.StdinPipe(); err != nil {
		return nil, fmt.Errorf("start the worker: %w", err)
	}
	stdout, err := w.cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("start the worker: %w", err)
	}
	if err := w.cmd.Start(); err != nil {
		return nil, fmt.Errorf("start the worker: %w", err)
	}
	go func() {
		receive(stdout, func(m message) { r.post(event{from: w, said: m}) })
		err := w.cmd.Wait()
		if err != nil {
			w.kill()
		}
		r.post(event{from: w, exited: true, err: err})
	}()
	return w, nil
}

func (r *run) post(e event) {
	select {
	case r.events <- e:
	case <-r.done:
	}
}

func (r *run) within(w *worker, d time.Duration) {
	w.unlimited()
	n := w.limits
	w.limit = time.AfterFunc(d, func() { r.post(event{from: w, expired: n}) })
}

func (w *worker) unlimited() {
	w.limits++
	if w.limit != nil {
		w.limit.Stop()
		w.limit = nil
	}
}

func (r *run) tell(w *worker, m message) {
	if err := send(w.stdin, m); err != nil {
		r.Log.Debug("tell the worker", "type", m.Type, "err", err)
	}
}

func (r *run) show(deploy *Deploy) {
	r.deploy = deploy
	r.tell(r.current, message{Type: tellDeploy, Deploy: deploy})
}

func (r *run) fail(w *worker, err error) {
	reason := w.reason
	if reason == "" && err != nil {
		reason = err.Error()
	}
	r.refuse(w.version, cmp.Or(reason, "途中で終わりました"))
}

func (r *run) refuse(version, reason string) {
	r.Log.Error("deploy failed", "version", version, "reason", reason)
	shown := Deploy{State: Failed, Version: version, At: time.Now(), Error: reason}
	if r.next != nil {
		shown.State, shown.Version = Waiting, r.next.version
	}
	r.show(&shown)
}

func (r *run) heard(w *worker, m message) {
	switch m.Type {
	case saidReady:
		w.version = m.Version
		switch w {
		case r.current:
			w.unlimited()
			r.start()
		case r.preparing:
			if !r.stopping {
				w.unlimited()
				r.offer()
			}
		}
	case saidServing:
		if w == r.current {
			r.served()
		}
	case saidDeploy:
		if w == r.current {
			r.prepare()
		}
	case saidLeaving:
		w.leaving = true
		r.within(w, r.Limits.Leave)
	case saidFailed:
		w.reason, w.lost = m.Error, m.StateUnreadable
	case passEvent:
		to := r.current
		if w == r.current {
			to = r.next
		}
		if to != nil {
			r.tell(to, message{Type: passEvent, Event: m.Event})
		}
	}
}

func (r *run) prepare() {
	if r.stopping {
		return
	}
	if r.preparing != nil {
		r.discard(r.preparing)
		r.preparing = nil
	}
	r.show(&Deploy{State: Preparing, At: time.Now()})
	w, err := r.launchCopy(true)
	if err != nil {
		r.refuse("", err.Error())
		return
	}
	r.preparing = w
	r.within(w, r.Limits.Prepare)
}

func (r *run) discard(w *worker) {
	r.end(w)
	r.remove(w.bin)
}

func (r *run) offer() {
	if r.next != nil {
		r.discard(r.next)
	}
	r.next, r.preparing = r.preparing, nil
	r.Log.Info("deploy waits for the running work", "version", r.next.version)
	r.show(&Deploy{State: Waiting, Version: r.next.version, At: time.Now()})
	r.current.leave = true
	r.tell(r.current, message{Type: tellLeave})
}

func (r *run) start() {
	if r.previous != "" {
		r.within(r.current, r.Limits.Start)
	}
	r.show(r.deploy)
	r.tell(r.current, message{Type: tellStart})
}

func (r *run) served() {
	r.current.serving = true
	r.current.unlimited()
	r.Log.Info("worker is serving", "version", r.current.version)
	if r.previous != "" {
		r.settled = time.After(r.Limits.Settle)
	} else {
		r.dropState()
	}
	if r.deploy == nil || r.deploy.State != Waiting || r.next != nil {
		return
	}
	if r.deploy.Error == "" {
		r.show(nil)
		return
	}
	r.show(&Deploy{State: Failed, At: r.deploy.At, Error: r.deploy.Error})
}

func (r *run) forgetPrevious() {
	r.settled = nil
	if r.previous != "" {
		r.remove(r.previous)
		r.previous = ""
		r.dropState()
	}
}

func (r *run) exited(w *worker, err error) (ended bool, _ error) {
	w.unlimited()
	if w != r.current {
		r.dropped(w, err)
		return false, nil
	}
	if r.stopping {
		return true, err
	}
	if err != nil {
		r.Log.Error("worker exited", "version", w.version, "err", err)
	}
	if r.next != nil && w.serving {
		if err := r.keepState(); err != nil {
			r.abandonNext(err)
		}
	}
	switch {
	case w.lost && r.previous == "" && r.next == nil && r.restoreState():
		return r.relaunch(w.bin)
	case r.next != nil:
		if w.serving {
			if r.previous != "" {
				r.remove(r.previous)
			}
			r.previous = w.bin
		} else {
			r.remove(w.bin)
		}
		r.settled = nil
		r.current, r.next = r.next, nil
		r.start()
		return false, nil
	case w.leave || w.leaving:
		return r.relaunch(w.bin)
	case r.previous != "":
		bin := r.previous
		r.previous, r.settled = "", nil
		r.fail(w, err)
		r.remove(w.bin)
		return r.relaunch(bin)
	}
	return true, err
}

func (r *run) abandonNext(err error) {
	version := r.next.version
	r.discard(r.next)
	r.next, r.settled = nil, nil
	r.refuse(version, "state.json の控えを作れないので、今の版を使い続けます: "+err.Error())
}

func (r *run) relaunch(bin string) (ended bool, err error) {
	r.current, err = r.launch(bin, false)
	return err != nil, err
}

func (r *run) dropped(w *worker, err error) {
	switch w {
	case r.preparing:
		r.preparing = nil
	case r.next:
		r.next = nil
	default:
		return
	}
	r.remove(w.bin)
	if r.stopping {
		return
	}
	r.fail(w, err)
	if r.next == nil && r.current.leave {
		r.current.leave = false
		r.tell(r.current, message{Type: tellStay})
	}
}
