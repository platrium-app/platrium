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
	Bucket string `json:"bucket" label:"Bucket" help:"Any name will do." example:"my-files"`
	Key    string `json:"key" label:"Access key" help:"Anything but a real key. It is stored like one: nobody sees it again." kind:"secret"`
	Pace   string `json:"pace" label:"Speed" help:"How long each step takes." kind:"choice" choices:"2=Two seconds,8=Eight seconds,0=No time at all"`
	Fails  string `json:"fails" label:"What goes wrong" help:"Shows how a problem looks." kind:"choice" choices:"nothing=Nothing,check=The settings are wrong,queue_once=Creating the queue fails the first time,event=The test event never arrives,later=The storage can't be reached a minute later"`
}

type mockEvent struct {
	Path string `json:"path"`
}

const mockType = "mock"

// Type describes the mock.
func (m Mock) Type() Type {
	return Describe(Description[mockSettings]{
		Name: mockType, Title: "Mock storage", StoresNothing: true,
		Description: "Pretends to be a bucket of a cloud provider, to try out how storage is added. It stores nothing, and only development builds have it.",
		Open:        func(context.Context, On[mockSettings]) (Backend, error) { return mockBackend{}, nil },
		Check: func(_ context.Context, on On[mockSettings]) error {
			if on.Settings.Fails == "later" {
				return errors.New("The bucket doesn't answer.")
			}
			return nil
		},
		Steps: []StepOf[mockSettings]{
			{
				Step: Step{ID: "check", Title: "Check the settings"},
				Do: func(ctx context.Context, w *Work[mockSettings]) error {
					if err := m.work(ctx, w.Settings); err != nil {
						return err
					}
					if w.Settings.Fails == "check" {
						return errors.New("The access key doesn't open the bucket " + w.Settings.Bucket + ".")
					}
					return nil
				},
			},
			{
				Step: Step{
					ID: "queue", Title: "Create a queue for the bucket's events",
					Warnings: []string{"Don't delete this queue. Without it, nobody can open new files."},
					Enter: []Field{{
						Name: "queue_url", Label: "Queue URL", Help: "The address of the queue you created. Here it has to start with mock://.",
						Kind: FieldText, Required: true, Example: "mock://queues/my-files-events",
					}},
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
		},
	})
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
		queue := EventQueue(mockType, w.ID, mockBackend{}.UploadEvents())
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

func (mockBackend) GenerateChunkUploadURLs(context.Context, map[string]ChunkUploadInfo) (map[string]string, error) {
	return nil, errMock
}

func (mockBackend) GenerateChunkDownloadURLs(context.Context, []fsops.ChunkCopy) (map[string]DownloadURL, error) {
	return nil, errMock
}

func (mockBackend) DeleteChunks(context.Context, []fsops.ChunkCopy) error { return nil }

func (mockBackend) ChunkSizes(context.Context, []fsops.ChunkCopy) (map[fsops.ChunkCopy]int64, error) {
	return nil, nil
}
