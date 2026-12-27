package redisconn

import (
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	for _, good := range []string{
		"redis://localhost:6379", "rediss://user:secret@redis.example.com:6379/2",
		"redis://a:6379?addr=b:6379", "redis://a:26379?master_name=main",
	} {
		if problems := Check("REDIS_URL", good); len(problems) != 0 {
			t.Errorf("%s: %q", good, problems)
		}
	}
	for _, bad := range []string{"", "localhost:6379", "http://localhost", "redis://", "redis://u:secret@host:port", "redis://u:secret@host/%zz"} {
		problems := Check("REDIS_URL", bad)
		if len(problems) != 1 || strings.Contains(problems[0], "secret") {
			t.Errorf("%s: %q", bad, problems)
		}
	}
}
