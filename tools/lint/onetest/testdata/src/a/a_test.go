package a

import "testing"

func TestMain(m *testing.M) { m.Run() }

func TestDue(t *testing.T) {}

func TestDueLate(t *testing.T) {} // want `^TestDueLate に対応する関数・メソッドが a\.go にありません`

func Test_parse(t *testing.T) {}

func TestParse(t *testing.T) {} // want `^TestParse に対応する`

func TestSpec_Key(t *testing.T) {}

func TestSpecKey(t *testing.T) {} // want `^TestSpecKey に対応する`

func TestSpec_reset(t *testing.T) {}

func Test_list_Len(t *testing.T) {}

func Test_pair_Swap(t *testing.T) {}

func TestOther(t *testing.T) {} // want `^TestOther に対応する`

func TestKnownBehavior(t *testing.T) {}

func TestE2EDueWithRealCLI(t *testing.T) {}

func Testing(t *testing.T) {}

func BenchmarkDueLate(b *testing.B) {}
