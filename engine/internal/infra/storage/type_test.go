package storage

import (
	"context"
	"errors"
	"math"
	"net/url"
	"strings"
	"testing"

	"platrium/internal/framework/form"
)

type sample struct {
	Name string `json:"name" label:"Name" help:"h"`
	Key  string `json:"key,omitempty" label:"Key" help:"h" kind:"secret"`
	Pick string `json:"pick" label:"Pick" help:"h" kind:"choice" choices:"a=First,b=Second"`
}

// sampleDriver is a Driver whose parts a test can take away.
type sampleDriver[S any] struct {
	name     string
	steps    []StepOf[S]
	teardown []UndoOf[S]
}

func (d sampleDriver[S]) About() About                                 { return About{Name: d.name, Title: "Sample"} }
func (d sampleDriver[S]) Setup() []StepOf[S]                           { return d.steps }
func (d sampleDriver[S]) Teardown() Teardown[S]                        { return Teardown[S]{Steps: d.teardown} }
func (d sampleDriver[S]) Open(context.Context, On[S]) (Backend, error) { return nil, nil }
func (d sampleDriver[S]) Check(context.Context, On[S]) error           { return nil }

func describeSample[S any](steps ...StepOf[S]) Type {
	return Describe[S](sampleDriver[S]{name: "sample", steps: steps})
}

// Such a type would only fail once an administrator uses it.
func TestDescriptionsThatMakeNoSense(t *testing.T) {
	do := func(context.Context, *Work[sample]) error { return nil }
	step := func(id string, enter ...form.Field) StepOf[sample] {
		return StepOf[sample]{Step: Step{ID: id, Title: "t", Enter: enter}, Do: do}
	}
	byHand := step("a", form.Field{Name: "x", Kind: form.Secret})
	byHand.ByHand = func(On[sample]) []Instruction { return nil }
	undo := func(id, undoes string) UndoOf[sample] {
		return UndoOf[sample]{
			Undo: Undo{ID: id, Title: "t", Undoes: undoes}, Do: func(context.Context, On[sample]) error { return nil },
			Leaves: func(On[sample]) string { return "" },
		}
	}
	unsaid := undo("a", "a")
	unsaid.Leaves = nil
	for what, describe := range map[string]func(){
		"two alike":           func() { describeSample(step("a"), step("a")) },
		"entered by nobody":   func() { describeSample(step("a", form.Field{Name: "x"})) },
		"a secret for nobody": func() { describeSample(byHand) },
		"a bad name":          func() { Describe[sample](sampleDriver[sample]{name: "Not-A-Name"}) },
		"undoes nothing":      func() { Describe[sample](sampleDriver[sample]{name: "a", teardown: []UndoOf[sample]{undo("a", "a")}}) },
		"doesn't say what stays": func() {
			Describe[sample](sampleDriver[sample]{name: "a", steps: []StepOf[sample]{step("a")}, teardown: []UndoOf[sample]{unsaid}})
		},
		"keys that nobody tries": func() {
			describeSample[struct {
				A string `json:"a" label:"A" help:"h" role:"key"`
			}]()
		},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s is fine", what)
				}
			}()
			describe()
		}()
	}
}

// Providers repeat what they were asked in their errors.
func TestErrorsLoseTheirSecrets(t *testing.T) {
	fields := form.Of[sample]()
	settings := map[string]string{"name": "photos", "key": "a/b+c", "pick": "a"}
	got := clean(errors.New("GET /photos?key="+url.QueryEscape("a/b+c")+": a/b+c is wrong\x00"), secretsIn(fields, settings))
	if strings.Contains(got, "a/b+c") || strings.Contains(got, "a%2Fb%2Bc") || !strings.Contains(got, "photos") || strings.Contains(got, "\x00") {
		t.Errorf("shown as %q", got)
	}
	if long := clean(errors.New(strings.Repeat("ä", 5000)), secretsIn(fields, settings)); len([]rune(long)) > maxMessage+1 {
		t.Errorf("%d letters", len([]rune(long)))
	}
}

func TestADiskWithoutRoom(t *testing.T) {
	if err := hasRoom(t.TempDir(), 1); err != nil {
		t.Errorf("a disk with room: %v", err)
	}
	if err := hasRoom(t.TempDir(), math.MaxUint64); !errors.Is(err, ErrFull) {
		t.Errorf("a disk without room: %v", err)
	}
	if err := hasRoom("/nothing/here", 1); err == nil || errors.Is(err, ErrFull) {
		t.Errorf("a disk that isn't there: %v", err)
	}
}
