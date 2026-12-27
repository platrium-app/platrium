package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"platrium/internal/framework/form"
	"platrium/internal/fsops"
	"platrium/internal/infra/storage"
)

// fakeStorage is a type of storage whose setup and removal fail as a test asks. Its test
// event goes through a real queue.
type fakeStorage struct{ queues storage.Queues }

type fakeSettings struct {
	Bucket string `json:"bucket" label:"Bucket" help:"Any." role:"place"`
	Key    string `json:"key" label:"Key" help:"Any." kind:"secret" role:"key"`
	Fails  string `json:"fails" label:"Fails" help:"What goes wrong." kind:"choice" choices:"nothing=Nothing,queue_once=The queue the first time,event=The event,removing=The removal"`
}

// fakeQueue is what somebody enters who made the queue themselves.
type fakeQueue struct {
	URL  string `json:"queue_url" label:"Queue URL" help:"Starts with fake://."`
	Keys string `json:"queue_keys" label:"Keys" help:"Any." kind:"choice" choices:"same=The same,other=Another"`
	Key  string `json:"queue_key" label:"Key of the queue" help:"Anything but wrong." kind:"secret" if:"queue_keys=other"`
}

func (f fakeStorage) About() storage.About {
	return storage.About{Name: "fake", Title: "Fake", Description: "Fails as asked."}
}

func (f fakeStorage) Open(context.Context, storage.On[fakeSettings]) (storage.Backend, error) {
	return fakeBackend{}, nil
}

func (f fakeStorage) Check(context.Context, storage.On[fakeSettings]) error { return nil }

func (f fakeStorage) TryKeys(context.Context, storage.On[fakeSettings]) error { return nil }

func (f fakeStorage) Setup() []storage.StepOf[fakeSettings] {
	return []storage.StepOf[fakeSettings]{
		{
			Step: storage.Step{ID: "check", Title: "Check"},
			Do:   func(context.Context, *storage.Work[fakeSettings]) error { return nil },
		},
		{
			Step: storage.Step{ID: "queue", Title: "Queue", Enter: form.Of[fakeQueue]()},
			Do: func(_ context.Context, w *storage.Work[fakeSettings]) error {
				if w.Settings.Fails == "queue_once" && w.Attempt == 1 {
					return errors.New("busy")
				}
				w.Set("queue_url", "fake://"+w.Settings.Bucket)
				return nil
			},
			ByHand: func(on storage.On[fakeSettings]) []storage.Instruction {
				return []storage.Instruction{{Text: "Make a queue.", Code: on.Settings.Bucket}}
			},
			Entered: func(_ context.Context, w *storage.Work[fakeSettings]) error {
				if w.Entered["queue_key"] == "wrong" {
					return errors.New("the key is wrong")
				}
				return nil
			},
		},
		{
			Step: storage.Step{ID: "notify", Title: "Notify"},
			Do:   func(context.Context, *storage.Work[fakeSettings]) error { return nil },
			ByHand: func(on storage.On[fakeSettings]) []storage.Instruction {
				return []storage.Instruction{{Text: "Send the events there.", Code: on.Results["queue_url"]}}
			},
		},
		{Step: storage.Step{ID: "test", Title: "Test"}, Do: f.test},
	}
}

func (f fakeStorage) Teardown() storage.Teardown[fakeSettings] {
	return storage.Teardown[fakeSettings]{
		Steps: []storage.UndoOf[fakeSettings]{{
			Undo: storage.Undo{ID: "queue", Title: "Delete the queue", Undoes: "queue"},
			Do: func(_ context.Context, on storage.On[fakeSettings]) error {
				if on.Settings.Fails == "removing" {
					return errors.New("no answer")
				}
				return nil
			},
			Leaves: func(on storage.On[fakeSettings]) string { return "The queue " + on.Results["queue_url"] },
		}},
		Stays: func(on storage.On[fakeSettings]) []string { return []string{"The bucket " + on.Settings.Bucket} },
	}
}

func (f fakeStorage) test(ctx context.Context, w *storage.Work[fakeSettings]) error {
	if path := w.Results["test_path"]; path != "" && w.Arrived(path) {
		return nil
	}
	if url := w.Results["queue_url"]; !strings.HasPrefix(url, "fake://") {
		return errors.New("there is no queue at " + url)
	}
	path := storage.TestPath()
	w.Set("test_path", path)
	if w.Settings.Fails != "event" {
		message, err := json.Marshal(path)
		if err != nil {
			return err
		}
		if err := f.queues.Publish(ctx, storage.EventQueue("fake", w.ID), message); err != nil {
			return err
		}
	}
	atMost := 15 * time.Second
	if w.Settings.Fails == "event" {
		atMost = 50 * time.Millisecond
	}
	return storage.Wait{For: "Waiting for the event.", AtMost: atMost, Otherwise: "The event never arrived."}
}

// fakeBackend only reads events.
type fakeBackend struct{ storage.Backend }

func (fakeBackend) UploadEvents() storage.UploadEvents {
	return storage.UploadEvents{Parse: func(message []byte) ([]string, error) {
		var path string
		err := json.Unmarshal(message, &path)
		return []string{path}, err
	}}
}

func (fakeBackend) DeleteChunks(context.Context, []fsops.ChunkCopy) error { return nil }
