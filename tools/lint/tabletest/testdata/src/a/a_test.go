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
	t.Run("two", func(t *testing.T) { // want `^7 行目のサブテストと同じ手順なので、テーブル駆動テストにまとめる$`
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
	if got := double(1); got != 2 { // want `^入力だけが違う確認が 3 個続くので、テーブル駆動テストにまとめる$`
		t.Errorf("got %d", got)
	}
	if got := double(2); got != 4 {
		t.Errorf("got %d", got)
	}
	if got := double(3); got != 6 {
		t.Errorf("got %d", got)
	}
	if got := triple(1); got != 3 { // want `^入力だけが違う確認が 2 個続く`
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
	t.Run("long", func(t *testing.T) { // want `のサブテストと同じ手順`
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
	t.Run("two", func(t *testing.T) { // want `のサブテストと同じ手順`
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
		if double(n) != 1 { // want `^入力だけが違う確認が 2 個続く`
			t.Error(n)
		}
		if double(n+1) != 2 {
			t.Error(n)
		}
	}
	select {
	case n := <-ch:
		if double(n) != 1 { // want `^入力だけが違う確認が 2 個続く`
			t.Error(n)
		}
		if double(n+1) != 2 {
			t.Error(n)
		}
	default:
	}
}

func TestSetup(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		c := &counter{}
		c.add(1, 2)
		if c.n != 3 {
			t.Error(c.n)
		}
	})
	t.Run("sets a field", func(t *testing.T) { // want `のサブテストと同じ手順`
		c := &counter{}
		c.n = 1
		c.add(1, 2, 3)
		if c.n != 7 {
			t.Error(c.n)
		}
		if c.n == 0 {
			t.Error("unchanged")
		}
	})
	t.Run("sets a function", func(t *testing.T) {
		c := &counter{}
		c.step = func() int { return 2 }
		c.add(1, 2)
		if c.n != 6 {
			t.Error(c.n)
		}
	})
	t.Run("other check", func(t *testing.T) {
		c := &counter{}
		c.add(1, 2)
		if c.n < 0 {
			t.Error(c.n)
		}
	})
	t.Run("more operations", func(t *testing.T) {
		c := &counter{}
		c.add(1, 2)
		c.add(3)
		if c.n != 6 {
			t.Error(c.n)
		}
	})
}

func TestInputs(t *testing.T) {
	m := map[string]int{"a": 1, "b": 2}
	if m["a"] != 1 {
		t.Error("a")
	}
	if m["b"] != 2 {
		t.Error("b")
	}
	if double(1) != 2 {
		t.Error("two")
	}
	if double(1) != 3 {
		t.Error("three")
	}
	if (&counter{n: 1}).value() != 1 { // want `^入力だけが違う確認が 2 個続く`
		t.Error("one")
	}
	if (&counter{n: 2}).value() != 2 {
		t.Error("two")
	}
	if got := double(1); got != 2 {
		t.Fatal(got)
	}
	if got := double(2); got != 4 {
		t.Fatal(got)
	}
}

func TestOrder(t *testing.T) {
	t.Run("checks last", func(t *testing.T) {
		c := &counter{}
		c.add(1)
		c.add(2)
		if c.n != 2 {
			t.Error(c.n)
		}
	})
	t.Run("checks between operations", func(t *testing.T) {
		c := &counter{}
		c.add(1)
		if c.n != 1 {
			t.Error(c.n)
		}
		c.add(2)
		if c.n != 2 {
			t.Error(c.n)
		}
	})
	t.Run("sets a field after a check", func(t *testing.T) {
		c := &counter{}
		c.add(1)
		c.add(2)
		if c.n != 2 {
			t.Error(c.n)
		}
		c.n = 5
		if c.n != 5 {
			t.Error(c.n)
		}
	})
}

func TestShadowedBuiltin(t *testing.T) {
	make := func() int { return 1 }
	t.Run("one", func(t *testing.T) {
		if make() != 1 {
			t.Error("make")
		}
	})
}

func TestArgumentCount(t *testing.T) {
	if sum() != 0 { // want `^入力だけが違う確認が 2 個続く`
		t.Error("none")
	}
	if sum(1) != 1 {
		t.Error("one")
	}
	t.Run("none", func(t *testing.T) {
		c := &counter{}
		c.add()
		if c.n != 0 {
			t.Error(c.n)
		}
	})
	t.Run("one", func(t *testing.T) { // want `のサブテストと同じ手順`
		c := &counter{}
		c.add(1)
		if c.n != 1 {
			t.Error(c.n)
		}
	})
}

func TestDifferentTargets(t *testing.T) {
	t.Run("adds in a check", func(t *testing.T) {
		c := &counter{}
		if got := double(1); got != 2 {
			t.Error(got)
		}
		if c.n != 0 {
			t.Error(c.n)
		}
	})
	t.Run("other function in a check", func(t *testing.T) {
		c := &counter{}
		if got := triple(1); got != 3 {
			t.Error(got)
		}
		if c.n != 0 {
			t.Error(c.n)
		}
	})
	t.Run("stores a result", func(t *testing.T) {
		c := &counter{}
		c.n = double(3)
		if c.value() != 6 {
			t.Error(c.n)
		}
	})
	t.Run("stores the result of another function", func(t *testing.T) {
		c := &counter{}
		c.n = triple(3)
		if c.value() != 9 {
			t.Error(c.n)
		}
	})
	t.Run("stores another result", func(t *testing.T) { // want `のサブテストと同じ手順`
		c := &counter{}
		c.n = double(4)
		if c.value() != 8 {
			t.Error(c.n)
		}
	})
}

func TestFuncArguments(t *testing.T) {
	t.Run("one step", func(t *testing.T) {
		c := &counter{}
		c.do(func(c *counter) { c.add(1) })
		if c.n != 1 {
			t.Error(c.n)
		}
	})
	t.Run("more steps", func(t *testing.T) { // want `のサブテストと同じ手順`
		c := &counter{}
		c.do(func(c *counter) {
			c.add(1)
			c.add(2)
		})
		if c.n != 3 {
			t.Error(c.n)
		}
	})
	t.Run("named function", func(t *testing.T) { // want `のサブテストと同じ手順`
		c := &counter{}
		c.do(reset)
		if c.n != 0 {
			t.Error(c.n)
		}
	})
	t.Run("one step in a bubble", func(t *testing.T) {
		bubble(t, func(t *testing.T) {
			c := &counter{}
			c.add(1)
			t.Log(c.n)
		})
	})
	t.Run("another function in a bubble", func(t *testing.T) {
		bubble(t, func(t *testing.T) {
			t.Log(triple(1))
		})
	})
	if got := apply(func() int { return 1 }); got != 1 { // want `^入力だけが違う確認が 2 個続く`
		t.Error(got)
	}
	if got := apply(func() int { return 2 }); got != 2 {
		t.Error(got)
	}
	if got := apply(func() int { return double(2) }); got != 4 {
		t.Error(got)
	}
	if got := apply(one); got != 1 {
		t.Error(got)
	}
}
