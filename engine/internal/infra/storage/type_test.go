package storage

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
)

type sample struct {
	Name string `json:"name" label:"Name" help:"h"`
	Key  string `json:"key,omitempty" label:"Key" help:"h" kind:"secret"`
	Pick string `json:"pick" label:"Pick" help:"h" kind:"choice" choices:"a=First,b=Second"`
}

func sampleType[S any](steps ...StepOf[S]) Description[S] {
	return Description[S]{
		Name: "sample", Title: "Sample", Steps: steps,
		Open:  func(context.Context, On[S]) (Backend, error) { return nil, nil },
		Check: func(context.Context, On[S]) error { return nil },
	}
}

func TestSettingsDescribeThemselves(t *testing.T) {
	got := Describe(sampleType[sample]()).Fields
	if len(got) != 3 || !got[0].Required || got[0].Kind != FieldText || got[1].Required || got[1].Kind != FieldSecret ||
		got[2].Kind != FieldChoice || len(got[2].Choices) != 2 || got[2].Choices[1] != (Choice{"b", "Second"}) {
		t.Errorf("described as %+v", got)
	}
}

// Such a type would only fail once an administrator uses it.
func TestDescriptionsThatMakeNoSense(t *testing.T) {
	do := func(context.Context, *Work[sample]) error { return nil }
	step := func(id string, enter ...Field) StepOf[sample] {
		return StepOf[sample]{Step: Step{ID: id, Title: "t", Enter: enter}, Do: do}
	}
	byHand := step("a", Field{Name: "x", Kind: FieldSecret})
	byHand.ByHand = func(On[sample]) []Instruction { return nil }
	badName := sampleType[sample]()
	badName.Name = "Not-A-Name"
	closed := sampleType[sample]()
	closed.Open = nil
	for what, describe := range map[string]func(){
		"no help": func() {
			Describe(sampleType[struct {
				A string `json:"a" label:"A"`
			}]())
		},
		"no string": func() {
			Describe(sampleType[struct {
				A int `json:"a" label:"A" help:"h"`
			}]())
		},
		"no choices": func() {
			Describe(sampleType[struct {
				A string `json:"a" label:"A" help:"h" kind:"choice"`
			}]())
		},
		"unknown kind": func() {
			Describe(sampleType[struct {
				A string `json:"a" label:"A" help:"h" kind:"color"`
			}]())
		},
		"two alike":          func() { Describe(sampleType(step("a"), step("a"))) },
		"entered by nobody":  func() { Describe(sampleType(step("a", Field{Name: "x"}))) },
		"a secret result":    func() { Describe(sampleType(byHand)) },
		"a bad name":         func() { Describe(badName) },
		"nothing to open it": func() { Describe(closed) },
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
	typ := Describe(sampleType[sample]())
	settings := map[string]string{"name": "photos", "key": "a/b+c", "pick": "a"}
	got := clean(errors.New("GET /photos?key="+url.QueryEscape("a/b+c")+": a/b+c is wrong\x00"), typ, settings)
	if strings.Contains(got, "a/b+c") || strings.Contains(got, "a%2Fb%2Bc") || !strings.Contains(got, "photos") || strings.Contains(got, "\x00") {
		t.Errorf("shown as %q", got)
	}
	if long := clean(errors.New(strings.Repeat("ä", 5000)), typ, settings); len([]rune(long)) > maxMessage+1 {
		t.Errorf("%d letters", len([]rune(long)))
	}
}
