//go:build !embed_ui

package storage

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"platrium/internal/fsops"
	"platrium/internal/infra/form"
)

// Mock is storage that doesn't exist. It is set up like a bucket of a cloud provider, and
// its steps take long, wait or fail as an administrator asked, so that everything about
// setting storage up can be tried without a provider. A release doesn't have it: those
// are built with the tag embed_ui.
type Mock struct {
	Queues Queues
	// Second is how long a second takes.
	Second time.Duration
}

// DevelopmentTypes returns the types that only exist in development builds.
func DevelopmentTypes(queues Queues) []Type {
	return []Type{Mock{Queues: queues, Second: time.Second}.Type()}
}

type mockSettings struct {
	Bucket string `json:"bucket" label:"Bucket" help:"Any name will do." example:"my-files" role:"place"`
	Key    string `json:"key" label:"Access key" help:"Anything but a real key. It is stored like one: nobody sees it again. The word wrong doesn't work when you change it later." kind:"secret" role:"key"`
	Pace   string `json:"pace" label:"Speed" help:"How long each step takes." kind:"choice" choices:"2=Two seconds,8=Eight seconds,0=No time at all"`
	Fails  string `json:"fails" label:"What goes wrong" help:"Shows how a problem looks." kind:"choice" choices:"nothing=Nothing,check=The settings are wrong,queue_once=Creating the queue fails the first time,event=The test event never arrives,later=The storage can't be reached a minute later,warn=Nothing but there is a warning,removing=Removing it fails"`
}

// mockQueue is what somebody enters who made the queue themselves.
type mockQueue struct {
	URL  string `json:"queue_url" label:"Queue URL" help:"The address of the queue you created. Here it has to start with mock://." example:"mock://queues/my-files-events"`
	Keys string `json:"queue_keys" label:"Keys for the queue" help:"Real storage asks for this too." kind:"choice" choices:"same=Use the same keys as for the bucket,other=Use another key"`
	Key  string `json:"queue_key" label:"Access key of the queue" help:"Anything but the word wrong will do." kind:"secret" if:"queue_keys=other"`
}

type mockEvent struct {
	Path string `json:"path"`
}

const mockType = "mock"

var (
	_ Driver[mockSettings]   = Mock{}
	_ KeyTrier[mockSettings] = Mock{}
)

// Type describes the mock.
func (m Mock) Type() Type { return Describe[mockSettings](m) }

// About implements Driver.
func (Mock) About() About {
	return About{
		Name: mockType, Title: "Mock storage", StoresNothing: true,
		Description: "Pretends to be a bucket of a cloud provider, to try out how storage is added. It stores nothing, and only development builds have it.",
	}
}

// Open implements Driver.
func (Mock) Open(context.Context, On[mockSettings]) (Backend, error) { return mockBackend{}, nil }

// Check implements Driver.
func (Mock) Check(_ context.Context, on On[mockSettings]) error {
	if on.Settings.Fails == "later" {
		return errors.New("The bucket doesn't answer.")
	}
	return nil
}

// TryKeys implements KeyTrier.
func (Mock) TryKeys(_ context.Context, on On[mockSettings]) error {
	if on.Settings.Key == "wrong" {
		return errors.New("The access key doesn't open the bucket " + on.Settings.Bucket + ".")
	}
	return nil
}

// Setup implements Driver.
func (m Mock) Setup() []StepOf[mockSettings] {
	return []StepOf[mockSettings]{
		{
			Step: Step{ID: "check", Title: "Check the settings"},
			Do: func(ctx context.Context, w *Work[mockSettings]) error {
				if err := m.work(ctx, w.Settings); err != nil {
					return err
				}
				if w.Settings.Fails == "check" {
					return errors.New("The access key doesn't open the bucket " + w.Settings.Bucket + ".")
				}
				if w.Settings.Fails == "warn" {
					w.Warn("Versioning is on for the bucket, so deleted files keep taking up space there.")
				}
				return nil
			},
		},
		{
			Step: Step{
				ID: "queue", Title: "Create a queue for the bucket's events",
				Warnings: []string{"Don't delete this queue. Without it, nobody can open new files."},
				Enter:    form.Of[mockQueue](),
			},
			Do: func(ctx context.Context, w *Work[mockSettings]) error {
				if err := m.work(ctx, w.Settings); err != nil {
					return err
				}
				if w.Settings.Fails == "queue_once" && w.Attempt == 1 {
					return errors.New("The provider is busy. Try again in a moment.")
				}
				w.Set("queue_url", "mock://queues/"+w.Settings.Bucket+"-events")
				return nil
			},
			ByHand: func(on On[mockSettings]) []Instruction {
				return []Instruction{
					{Text: "Create a queue in the region of the bucket. It must keep messages for 14 days.", Code: on.Settings.Bucket + "-events"},
					{Text: "Let only the bucket send messages to it, with this policy.", Code: mockPolicy(on.Settings.Bucket)},
				}
			},
			Entered: func(_ context.Context, w *Work[mockSettings]) error {
				if w.Entered["queue_key"] == "wrong" {
					return errors.New("the queue can't be reached with these keys")
				}
				return nil
			},
		},
		{
			Step: Step{
				ID: "notify", Title: "Have the bucket send its events to the queue",
				Warnings: []string{"Other notifications of the bucket stay as they are."},
			},
			Do: func(ctx context.Context, w *Work[mockSettings]) error { return m.work(ctx, w.Settings) },
			ByHand: func(on On[mockSettings]) []Instruction {
				return []Instruction{{Text: "Open the notifications of the bucket " + on.Settings.Bucket + " and send “object created” to this queue.", Code: on.Results["queue_url"]}}
			},
		},
		{Step: Step{ID: "test", Title: "Upload a test file and wait for its event"}, Do: m.test},
	}
}

// Teardown implements Driver.
func (m Mock) Teardown() Teardown[mockSettings] {
	return Teardown[mockSettings]{
		Steps: []UndoOf[mockSettings]{
			{
				Undo: Undo{ID: "notify", Title: "Stop the bucket's events", Undoes: "notify"},
				Do:   func(ctx context.Context, on On[mockSettings]) error { return m.work(ctx, on.Settings) },
				Leaves: func(on On[mockSettings]) string {
					return "The notification of the bucket " + on.Settings.Bucket
				},
			},
			{
				Undo: Undo{ID: "queue", Title: "Delete the queue", Undoes: "queue"},
				Do: func(ctx context.Context, on On[mockSettings]) error {
					if err := m.work(ctx, on.Settings); err != nil || on.Settings.Fails != "removing" {
						return err
					}
					return errors.New("The provider doesn't answer.")
				},
				Leaves: func(on On[mockSettings]) string { return "The queue " + on.Results["queue_url"] },
			},
		},
		Stays: func(on On[mockSettings]) []string { return []string{"The bucket " + on.Settings.Bucket} },
	}
}

// work takes as long as an administrator asked.
func (m Mock) work(ctx context.Context, s mockSettings) error {
	seconds := time.Duration(0)
	if s.Pace != "" {
		seconds = time.Duration(s.Pace[0] - '0')
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(seconds * m.Second):
		return nil
	}
}

// test does what the test of a real bucket does: it stores an object, and is done once
// the event about it came through the queue and the worker.
func (m Mock) test(ctx context.Context, w *Work[mockSettings]) error {
	if path := w.Results["test_path"]; path != "" && w.Arrived(path) {
		return nil
	}
	if url := w.Results["queue_url"]; !strings.HasPrefix(url, "mock://") {
		return errors.New("There is no queue at " + url + ".")
	}
	if err := m.work(ctx, w.Settings); err != nil {
		return err
	}
	path := TestPath()
	w.Set("test_path", path)
	if w.Settings.Fails != "event" {
		message, err := json.Marshal(mockEvent{path})
		if err != nil {
			return err
		}
		queue := EventQueue(mockType, w.ID)
		time.AfterFunc(3*m.Second, func() {
			if err := m.Queues.Publish(context.WithoutCancel(ctx), queue, message); err != nil {
				log.Printf("storage: the mock could not send its event: %v", err)
			}
		})
	}
	return Wait{
		For: "The test file is stored. Now its event has to arrive in the queue.", AtMost: 30 * m.Second,
		Otherwise: "The event about the test file never arrived. Check that the bucket sends its notifications to the queue.",
	}
}

func mockPolicy(bucket string) string {
	raw, _ := json.MarshalIndent(map[string]any{
		"Effect": "Allow", "Action": "SendMessage", "Condition": map[string]string{"SourceBucket": bucket},
	}, "", "  ")
	return string(raw)
}

// mockBackend only reads events.
type mockBackend struct{}

var errMock = errors.New("the mock storage stores nothing")

func (mockBackend) UploadEvents() UploadEvents {
	return UploadEvents{Parse: func(message []byte) ([]string, error) {
		var e mockEvent
		err := json.Unmarshal(message, &e)
		return []string{e.Path}, err
	}}
}

func (mockBackend) GenerateChunkUploadURLs(context.Context, map[string]ChunkUploadInfo) (map[string]Upload, error) {
	return nil, errMock
}

func (mockBackend) GenerateChunkDownloadURLs(context.Context, []fsops.ChunkCopy) (map[string]DownloadURL, error) {
	return nil, errMock
}

func (mockBackend) DeleteChunks(context.Context, []fsops.ChunkCopy) error { return nil }

func (mockBackend) ChunkSizes(context.Context, []fsops.ChunkCopy) (map[fsops.ChunkCopy]int64, error) {
	return nil, nil
}
