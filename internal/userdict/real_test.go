package userdict

import (
	"bufio"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// TestRealRecord compares a record with its compacted copy, when given:
// NEOSKKD_OLD (before) and NEOSKKD_NEW (after).
func TestRealRecord(t *testing.T) {
	old, cur := os.Getenv("NEOSKKD_OLD"), os.Getenv("NEOSKKD_NEW")
	if old == "" || cur == "" {
		t.Skip("NEOSKKD_OLD and NEOSKKD_NEW not set")
	}
	read := func(path string) (*state, int) {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		st := newState()
		n := 0
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var op Op
			if json.Unmarshal(sc.Bytes(), &op) == nil {
				st.apply(op)
				n++
			}
		}
		return st, n
	}
	a, na := read(old)
	b, nb := read(cur)
	ea, eb := a.entries(), b.entries()
	t.Logf("%d lines → %d, %d readings, horizon %v", na, nb, len(eb), b.horizon)
	if !reflect.DeepEqual(ea, eb) {
		for k := range ea {
			if !reflect.DeepEqual(ea[k], eb[k]) {
				t.Errorf("%s: %+v / %+v", k, ea[k], eb[k])
			}
		}
		t.Fatal("differ")
	}
}
