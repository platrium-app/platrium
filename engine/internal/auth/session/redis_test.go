package session

import (
	"crypto/rand"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2"

	"platrium/internal/connectors/redis"
	"platrium/internal/connectors/redis/redistest"
)

var _ scs.CtxStore = (*RedisStore)(nil)

func TestRedisStore(t *testing.T) {
	client, err := redisconn.Open(t.Context(), redistest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	name := rand.Text()
	s, restarted, other := NewRedisStore(client, name), NewRedisStore(client, name), NewRedisStore(client, rand.Text())

	if err := s.Commit("a", []byte("one"), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.Commit("a", []byte("two"), time.Now().Add(1500*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if b, found, err := restarted.Find("a"); err != nil || !found || string(b) != "two" {
		t.Errorf("%q, %v, %v", b, found, err)
	}
	if _, found, err := other.Find("a"); err != nil || found {
		t.Errorf("another installation has it: %v, %v", found, err)
	}
	time.Sleep(1700 * time.Millisecond)
	if _, found, err := s.Find("a"); err != nil || found {
		t.Errorf("it didn't end: %v, %v", found, err)
	}
	if err := s.Commit("b", nil, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Delete("b"); err != nil {
			t.Error(err)
		}
	}
	if _, found, _ := s.Find("b"); found {
		t.Error("it is still there")
	}
}
