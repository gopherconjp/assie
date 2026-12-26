package a

import "testing"

func TestSubtests(t *testing.T) {
	two := 2
	t.Run("one", func(t *testing.T) {
		if got := double(1); got != 2 {
			t.Errorf("got %d", got)
		}
	})
	t.Run("other function", func(t *testing.T) {
		if got := triple(1); got != 3 {
			t.Errorf("got %d", got)
		}
	})
	t.Run("two", func(t *testing.T) { // want `^7 行目のサブテストと値だけが違うので、テーブル駆動テストにまとめる$`
		if got := double(two); got != two+two {
			t.Errorf("two: got %d", got)
		}
	})
	t.Run("negative", func(t *testing.T) { // want `^7 行目のサブテスト`
		if got := double(-1); got != -2 {
			t.Errorf("got %d", got)
		}
	})
	t.Run("other operator", func(t *testing.T) {
		if got := double(1); got == 3 {
			t.Errorf("got %d", got)
		}
	})
	t.Run("more steps", func(t *testing.T) {
		if got := double(1); got != 2 {
			t.Errorf("got %d", got)
		}
		t.Log("done")
	})
}

func TestLiterals(t *testing.T) {
	t.Run("positive", func(t *testing.T) {
		ns, ok := []int{1}, true
		t.Log(ns, ok)
	})
	t.Run("negative", func(t *testing.T) { // want `^41 行目のサブテスト`
		ns, ok := []int{-1, -2}, false
		t.Log(ns, ok)
	})
}

func TestFuncValues(t *testing.T) {
	t.Run("returns", func(t *testing.T) {
		r := &runner{run: func() int { return 1 }}
		t.Log(call(*r))
	})
	t.Run("returns another", func(t *testing.T) { // want `^52 行目のサブテスト`
		r := &runner{run: func() int { return 2 }}
		t.Log(call(*r))
	})
	t.Run("panics", func(t *testing.T) {
		r := &runner{run: func() int { panic("x") }}
		t.Log(call(*r))
	})
	t.Run("argument returns", func(t *testing.T) {
		t.Log(call(runner{run: func() int { return 1 }}))
	})
	t.Run("argument panics", func(t *testing.T) {
		t.Log(call(runner{run: func() int { panic("x") }}))
	})
	t.Run("spread", func(t *testing.T) {
		n := sum([]int{1}...)
		t.Log(n)
	})
	t.Run("not spread", func(t *testing.T) {
		n := sum(1)
		t.Log(n)
	})
}

func TestChecks(t *testing.T) {
	if got := double(1); got != 2 { // want `^値だけが違う確認が 3 個続くので、テーブル駆動テストにまとめる$`
		t.Errorf("got %d", got)
	}
	if got := double(2); got != 4 {
		t.Errorf("got %d", got)
	}
	if got := double(3); got != 6 {
		t.Errorf("got %d", got)
	}
	if got := triple(1); got != 3 {
		t.Errorf("got %d", got)
	}
	if got := triple(2); got != 6 {
		t.Errorf("got %d", got)
	}
}

func TestSteps(t *testing.T) {
	n := 1
	if n != 1 {
		t.Fatal(n)
	}
	n++
	if n != 2 {
		t.Fatal(n)
	}
	n++
	if n != 3 {
		t.Fatal(n)
	}
}

func TestNotChecks(t *testing.T) {
	n := 1
	if n > 1 {
		n = double(1)
	}
	if n > 2 {
		n = double(2)
	}
	if n > 3 {
		n = double(3)
	}
}

func TestTable(t *testing.T) {
	for _, n := range []int{1, 2} {
		t.Run("table", func(t *testing.T) {
			if got := double(n); got != n+n {
				t.Errorf("got %d", got)
			}
		})
	}
}

func TestTypes(t *testing.T) {
	t.Run("runner", func(t *testing.T) {
		v := &runner{}
		t.Log(v)
	})
	t.Run("counter", func(t *testing.T) {
		v := &counter{n: 1}
		t.Log(v)
	})
}

func TestTypeArguments(t *testing.T) {
	t.Run("new runner", func(t *testing.T) {
		v := new(runner)
		t.Log(v)
	})
	t.Run("new counter", func(t *testing.T) {
		v := new(counter)
		t.Log(v)
	})
	t.Run("short", func(t *testing.T) {
		v := make([]int, 1)
		t.Log(v)
	})
	t.Run("long", func(t *testing.T) { // want `のサブテストと値だけが違う`
		v := make([]int, 9)
		t.Log(v)
	})
	t.Run("strings", func(t *testing.T) {
		v := make([]string, 1)
		t.Log(v)
	})
}

func TestElidedTypes(t *testing.T) {
	t.Run("one", func(t *testing.T) {
		rs := []runner{{}, {run: func() int { return 1 }}}
		t.Log(rs)
	})
	t.Run("two", func(t *testing.T) { // want `のサブテストと値だけが違う`
		rs := []runner{{}, {run: func() int { return 2 }}}
		t.Log(rs)
	})
}

func TestSubtestSteps(t *testing.T) {
	c := &counter{}
	t.Run("before", func(t *testing.T) {
		if c.n != 0 {
			t.Error(c.n)
		}
	})
	c.n++
	t.Run("after", func(t *testing.T) {
		if c.n != 1 {
			t.Error(c.n)
		}
	})
}

func TestClauses(t *testing.T) {
	ch := make(chan int)
	switch n := 1; n {
	case 1:
		if n != 1 { // want `^値だけが違う確認が 3 個続く`
			t.Error(n)
		}
		if n != 2 {
			t.Error(n)
		}
		if n != 3 {
			t.Error(n)
		}
	}
	select {
	case n := <-ch:
		if n != 1 { // want `^値だけが違う確認が 3 個続く`
			t.Error(n)
		}
		if n != 2 {
			t.Error(n)
		}
		if n != 3 {
			t.Error(n)
		}
	default:
	}
}
