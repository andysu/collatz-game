package tasks

import (
	"errors"
	"math/big"
	"testing"
)

func TestSigma(t *testing.T) {
	for n, want := range map[int64]uint64{3: 6, 7: 11, 27: 96, 2: 1, 5: 3} {
		if got, ok := Sigma(big.NewInt(n), 1000); !ok || got != want {
			t.Errorf("σ(%d) = %d, %v; want %d", n, got, ok, want)
		}
	}
	if _, ok := Sigma(big.NewInt(27), 95); ok {
		t.Error("σ(27) found within 95 steps")
	}
}

func TestParityVector(t *testing.T) {
	// 3 -> 5 -> 8 -> 4 -> 2: parities 1, 1, 0, 0.
	if v := ParityVector(big.NewInt(3), 4); v.Int64() != 3 {
		t.Fatalf("got %s", v)
	}
	// 27 -> 41 -> 62 -> 31 -> 47: parities 1, 1, 0, 1 (bit i is step i).
	if v := ParityVector(big.NewInt(27), 4); v.Int64() != 0b1011 {
		t.Fatalf("got %b", v)
	}
}

func TestPredecessor(t *testing.T) {
	for m, want := range map[int64]int64{5: 3, 2: 1, 4: 0, 6: 0, 8: 5, 11: 7, 0: 0, -1: 0} {
		if got := Predecessor(big.NewInt(m)); got.Int64() != want {
			t.Errorf("predecessor(%d) = %s; want %d", m, got, want)
		}
	}
	for m := int64(1); m < 200; m++ {
		x := Predecessor(big.NewInt(m)).Int64()
		if (x != 0) != (m%3 == 2) || x != 0 && (x%2 != 1 || (3*x+1)/2 != m) {
			t.Fatalf("predecessor(%d) = %d", m, x)
		}
	}
}

func TestFamilies(t *testing.T) {
	for _, id := range []ID{C1, S1, S3} {
		f, err := Lookup(id)
		if err != nil || f.ID != id || f.Name != Name(id) || f.AnswerLen != 1 {
			t.Fatalf("%d: %+v, %v", id, f, err)
		}
		for level := 1; level <= 8; level++ {
			for req := uint64(0); req < 20; req++ {
				inst := f.Generate(level, Stream(1, id, level, 5, 9, req))
				n := inst.Params[0]
				if n.BitLen() != BitsPerLevel*level || inst.Level != level || inst.Family != id {
					t.Fatalf("%s level %d: parameter %s", f.Name, level, n)
				}
				var want *big.Int
				switch id {
				case C1:
					s, _ := Sigma(n, SigmaBudget)
					want = new(big.Int).SetUint64(s)
					if n.Bit(0) != 1 {
						t.Fatalf("C1: even n %s", n)
					}
				case S1:
					if inst.Params[1].Int64() != int64(BitsPerLevel*level) {
						t.Fatalf("S1: k = %s", inst.Params[1])
					}
					want = ParityVector(n, BitsPerLevel*level)
				case S3:
					want = Predecessor(n)
				}
				if !f.Check(inst, []*big.Int{want}) {
					t.Fatalf("%s: the correct answer is rejected", f.Name)
				}
				if f.Check(inst, []*big.Int{new(big.Int).Add(want, big.NewInt(1))}) || f.Check(inst, nil) || f.Check(inst, []*big.Int{nil}) {
					t.Fatalf("%s: a wrong answer is accepted", f.Name)
				}
			}
		}
	}
	for _, id := range []ID{0, C5, S2, R2, P1, NumIDs} {
		if _, err := Lookup(id); !errors.Is(err, ErrUnknownFamily) || Implemented(id) {
			t.Errorf("%d: %v", id, err)
		}
	}
	if Name(P1) != "P1" || Name(0) != "" || Name(NumIDs) != "" {
		t.Fatal("Name")
	}
}

func TestStream(t *testing.T) {
	a := Stream(1, C1, 2, 3, 4, 5).Uint64()
	if a != Stream(1, C1, 2, 3, 4, 5).Uint64() {
		t.Fatal("stream not deterministic")
	}
	for i, s := range []uint64{Stream(2, C1, 2, 3, 4, 5).Uint64(), Stream(1, S1, 2, 3, 4, 5).Uint64(), Stream(1, C1, 3, 3, 4, 5).Uint64(),
		Stream(1, C1, 2, 4, 4, 5).Uint64(), Stream(1, C1, 2, 3, 5, 5).Uint64(), Stream(1, C1, 2, 3, 4, 6).Uint64()} {
		if s == a {
			t.Fatalf("argument %d does not change the stream", i)
		}
	}
}
