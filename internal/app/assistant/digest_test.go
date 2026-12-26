package assistant

import "testing"

func Test_digest_keepsFailing(t *testing.T) {
	t.Parallel()
	var d digest
	for i := range maxFreshFails {
		if d.keepsFailing() {
			t.Fatalf("gave up after %d failures", i)
		}
		d.onFreshFail()
	}
	if !d.keepsFailing() {
		t.Errorf("still trying after %d failures", maxFreshFails)
	}
}
