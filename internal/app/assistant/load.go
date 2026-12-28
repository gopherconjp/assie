package assistant

func (a *Assistant) Accept() bool { return a.work.Enter() }

func (a *Assistant) Release() { a.work.Exit() }

func (a *Assistant) Go(fn func()) { a.work.Start(fn) }

func (a *Assistant) Stay() { a.work.CloseWhenIdle(nil) }

func (a *Assistant) LeaveWhenIdle(leave func()) {
	a.work.CloseWhenIdle(func() bool {
		if err := a.st.Flush(); err != nil {
			a.log.Error("stay until the state is saved", "err", err)
			return false
		}
		leave()
		return true
	})
}
