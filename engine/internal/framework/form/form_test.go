package form

import (
	"errors"
	"maps"
	"testing"

	"platrium/internal/apperr"
)

type sample struct {
	Name  string `json:"name" label:"Name" help:"h" role:"place"`
	Keys  string `json:"keys" label:"Keys" help:"h" kind:"choice" choices:"none=None,other=Others"`
	KeyID string `json:"key_id,omitempty" label:"Key ID" help:"h" role:"key"`
	Key   string `json:"key,omitempty" label:"Key" help:"h" kind:"secret" role:"key"`
	Token string `json:"token" label:"Token" help:"h" kind:"secret" if:"keys=other"`
}

func TestFieldsDescribeThemselves(t *testing.T) {
	got := Of[sample]()
	if len(got) != 5 || !got[0].Required || got[0].Kind != Text || !got[0].Place || got[1].Kind != OneOf || got[1].Choices[1] != (Choice{"other", "Others"}) ||
		got[3].Required || got[3].Kind != Secret || !got[3].Key || *got[4].OnlyIf != (Condition{"keys", "other"}) {
		t.Errorf("described as %+v", got)
	}
	if s := Into[sample](map[string]string{"name": "n", "token": "t"}); s != (sample{Name: "n", Token: "t"}) {
		t.Errorf("got %+v", s)
	}
}

func TestFormsThatMakeNoSense(t *testing.T) {
	for what, describe := range map[string]func() []Field{
		"no struct": Of[string],
		"no help": Of[struct {
			A string `json:"a" label:"A"`
		}],
		"no string": Of[struct {
			A int `json:"a" label:"A" help:"h"`
		}],
		"no choices": Of[struct {
			A string `json:"a" label:"A" help:"h" kind:"choice"`
		}],
		"unknown kind": Of[struct {
			A string `json:"a" label:"A" help:"h" kind:"color"`
		}],
		"depends on nothing": Of[struct {
			A string `json:"a" label:"A" help:"h" if:"b=c"`
		}],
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

func TestCheck(t *testing.T) {
	fields := Of[sample]()
	for what, c := range map[string]struct {
		values map[string]string
		ok     bool
	}{
		"all there":          {map[string]string{"name": "n", "keys": "other", "token": "t"}, true},
		"not asked for":      {map[string]string{"name": "n", "keys": "none"}, true},
		"missing":            {map[string]string{"keys": "none"}, false},
		"missing, if asked":  {map[string]string{"name": "n", "keys": "other"}, false},
		"given, but unasked": {map[string]string{"name": "n", "keys": "none", "token": "t"}, false},
		"no such choice":     {map[string]string{"name": "n", "keys": "all"}, false},
		"no such field":      {map[string]string{"name": "n", "keys": "none", "x": "y"}, false},
		"not text":           {map[string]string{"name": "a\x00", "keys": "none"}, false},
	} {
		if err := Check(fields, c.values); (err == nil) != c.ok || err != nil && !errors.Is(err, apperr.ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func TestReplacingKeys(t *testing.T) {
	fields, before := Of[sample](), map[string]string{"name": "n", "keys": "none", "key_id": "1", "key": "old"}
	got, err := ReplaceKeys(fields, before, map[string]string{"key_id": "2", "key": "new"})
	if err != nil || !maps.Equal(got, map[string]string{"name": "n", "keys": "none", "key_id": "2", "key": "new"}) || before["key"] != "old" {
		t.Errorf("got %v, %v", got, err)
	}
	if got, err := ReplaceKeys(fields, before, nil); err != nil || got["key"] != "" {
		t.Errorf("an old key stays: %v, %v", got, err)
	}
	if _, err := ReplaceKeys(fields, before, map[string]string{"name": "other"}); err == nil {
		t.Error("something else than the keys was replaced")
	}
}

func TestKeepingSecrets(t *testing.T) {
	fields, kept := Of[sample](), map[string]string{"key": "old", "token": "t"}
	if got := Keep(fields, map[string]string{"key_id": "1", "keys": "other"}, kept); got["key"] != "old" || got["token"] != "t" {
		t.Errorf("lost: %v", got)
	}
	if got := Keep(fields, map[string]string{"key_id": "", "keys": "other"}, kept); got["key"] != "" || got["token"] != "t" {
		t.Errorf("without a key ID there is no key: %v", got)
	}
	if got := Keep(fields, map[string]string{"keys": "none"}, kept); got["token"] != "" {
		t.Errorf("a token that isn't needed any more stays: %v", got)
	}
}
