package archive

import (
	"errors"
	"strings"
	"testing"

	"github.com/andysu/collatz-game/measure"
	"github.com/andysu/collatz-game/tasks"
)

func TestCellOf(t *testing.T) {
	for _, c := range []struct {
		d    Descriptor
		want Cell
	}{
		{Descriptor{Length: 1}, Cell{0, 0, 0, 0, 1}},
		{Descriptor{Family: "S1", Level: 3, SubmitBits: 41, FuelShare: 0.5, Length: 12}, Cell{3, 3, 4, 2, 4}},
		{Descriptor{Family: "P1", Level: 9, SubmitBits: 8, FuelShare: 1, Length: 200}, Cell{7, 4, 1, 3, 8}},
		{Descriptor{SubmitBits: 1, FuelShare: 0.2499, Length: 127}, Cell{0, 0, 1, 0, 7}},
		{Descriptor{SubmitBits: 9}, Cell{0, 0, 2, 0, 0}},
		{Descriptor{SubmitBits: 512}, Cell{0, 0, 7, 0, 0}},
		{Descriptor{SubmitBits: 513}, Cell{0, 0, 8, 0, 0}},
		{Descriptor{SubmitBits: 1 << 20}, Cell{0, 0, 8, 0, 0}},
	} {
		if got := CellOf(c.d); got != c.want {
			t.Errorf("CellOf(%+v) = %v, want %v", c.d, got, c.want)
		}
	}
	if GridSize != 8*5*9*4*9 {
		t.Errorf("grid size %d", GridSize)
	}
	d := Describe(measure.Behavior{Family: tasks.C5, Level: 2, SubmitBits: 3, FuelShare: 0.1, Length: 7})
	if d != (Descriptor{Family: "C5", Level: 2, SubmitBits: 3, FuelShare: 0.1, Length: 7}) {
		t.Errorf("Describe: %+v", d)
	}
}

func TestQualityCompare(t *testing.T) {
	a := Quality{Correct: 2, Income: 1, Records: 0}
	for _, c := range []struct {
		b    Quality
		want int
	}{
		{Quality{Correct: 1, Income: 100, Records: 100}, 1},
		{Quality{Correct: 2, Income: 2}, -1},
		{Quality{Correct: 2, Income: 1, Records: 1}, -1},
		{a, 0},
	} {
		if got := a.Compare(c.b); got != c.want {
			t.Errorf("%+v vs %+v: %d, want %d", a, c.b, got, c.want)
		}
	}
}

func TestReadAll(t *testing.T) {
	good := `{"seq":0,"hash":"a"}` + "\n" + `{"seq":1,"hash":"b"}` + "\n"
	if es, err := ReadAll(strings.NewReader(good)); err != nil || len(es) != 2 || es[1].Hash != "b" {
		t.Fatalf("%v %+v", err, es)
	}
	for name, s := range map[string]string{
		"unfinished": good + `{"seq":2`,
		"seq gap":    `{"seq":1,"hash":"a"}` + "\n",
		"no hash":    `{"seq":0}` + "\n",
		"not json":   "x\n",
	} {
		if _, err := ReadAll(strings.NewReader(s)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if es, err := ReadAll(strings.NewReader(good + `{"seq":2`)); len(es) != 2 || err == nil {
		t.Errorf("the complete lines before an unfinished one: %d, %v", len(es), err)
	}
}
