package redirect

import (
	"strings"
	"testing"
)

func TestSafeReturnTo(t *testing.T) {
	for in, want := range map[string]string{
		"":                                       "/",
		"/home":                                  "/home",
		"/folder/1?x=2#y":                        "/folder/1?x=2#y",
		"//evil.com":                             "/",
		"https://evil.com":                       "/",
		"/\\evil.com":                            "/",
		"evil.com":                               "/",
		"/ok\r\nSet-Cookie: a=b":                 "/",
		"/" + strings.Repeat("a", maxReturnTo):   "/", // it rides in a cookie
		"/" + strings.Repeat("a", maxReturnTo-1): "/" + strings.Repeat("a", maxReturnTo-1),
	} {
		if got := SafeReturnTo(in); got != want {
			t.Errorf("SafeReturnTo(%.40q) = %.40q, want %.40q", in, got, want)
		}
	}
}
