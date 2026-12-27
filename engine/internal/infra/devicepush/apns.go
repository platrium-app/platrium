package devicepush

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"platrium/internal/framework/driver"
)

const (
	apnsProduction = "https://api.push.apple.com"
	apnsSandbox    = "https://api.sandbox.push.apple.com"

	// Apple refuses a sign-in that is older than an hour, and one that is renewed more
	// often than every 20 minutes.
	apnsSignInAge = 45 * time.Minute

	// keepFor is how long a service holds a push for a device it can't reach.
	keepFor = 24 * time.Hour
	// sendTimeout bounds one request to a service.
	sendTimeout = 15 * time.Second
)

// APNsConfig is for Apple's push service.
type APNsConfig struct {
	KeyFile string `env:"APNS_KEY_FILE" help:"The .p8 file with your key for Apple's push service."`
	KeyID   string `env:"APNS_KEY_ID" help:"The ID of that key, 10 characters."`
	TeamID  string `env:"APNS_TEAM_ID" help:"The ID of your Apple developer team, 10 characters."`
	Topic   string `env:"APNS_TOPIC" envDefault:"org.platrium.Platrium" help:"The bundle ID of the Apple app."`
	Sandbox bool   `env:"APNS_SANDBOX" help:"true for apps that were installed by Xcode."`
}

type apnsDriver struct{ c APNsConfig }

func (apnsDriver) Shareable() bool { return true }

func (d apnsDriver) Check() []string {
	var problems []string
	for _, s := range []struct{ name, value string }{
		{"APNS_KEY_ID", d.c.KeyID}, {"APNS_TEAM_ID", d.c.TeamID}, {"APNS_TOPIC", d.c.Topic},
	} {
		if s.value == "" {
			problems = append(problems, s.name+" is not set, and DEVICEPUSH_DRIVERS=apns needs it.")
		}
	}
	if d.c.KeyFile == "" {
		problems = append(problems, "APNS_KEY_FILE is not set, and DEVICEPUSH_DRIVERS=apns needs it.")
	} else if _, err := readAPNsKey(d.c.KeyFile); err != nil {
		problems = append(problems, fmt.Sprintf("APNS_KEY_FILE can't be used: %v.", err))
	}
	return problems
}

func (d apnsDriver) Open(context.Context) (Sender, error) {
	key, err := readAPNsKey(d.c.KeyFile)
	if err != nil {
		return nil, err
	}
	url := apnsProduction
	if d.c.Sandbox {
		url = apnsSandbox
	}
	return &apns{c: d.c, key: key, url: url, http: &http.Client{Timeout: sendTimeout}, now: time.Now}, nil
}

var _ driver.Driver[Sender] = apnsDriver{}

func readAPNsKey(path string) (*ecdsa.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("it is not a .p8 file")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("it has no key: %w", err)
	}
	ec, ok := key.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("it has another kind of key")
	}
	return ec, nil
}

type apns struct {
	c    APNsConfig
	key  *ecdsa.PrivateKey
	url  string
	http *http.Client
	now  func() time.Time

	mu       sync.Mutex
	signIn   string
	signedAt time.Time
}

func (*apns) Transports() []Transport { return []Transport{APNS} }

func (a *apns) Send(ctx context.Context, to Target, p Push) error {
	topic, kind, priority := a.c.Topic, "alert", "10"
	body := map[string]any{}
	for k, v := range p.Data {
		body[k] = v
	}
	switch {
	case to.Purpose == FileProvider:
		// The system reads these itself and calls our extension.
		topic, kind = a.c.Topic+".pushkit.fileprovider", "fileprovider"
		body = map[string]any{"container-identifier": "NSFileProviderWorkingSetContainerItemIdentifier", "domain": to.Domain}
	case p.Kind == Wake:
		kind, priority = "background", "5"
		body["aps"] = map[string]any{"content-available": 1}
	default:
		body["aps"] = map[string]any{"alert": map[string]string{"title": p.Title, "body": p.Body}, "sound": "default"}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.url+"/3/device/"+to.Token, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	signIn, err := a.token()
	if err != nil {
		return err
	}
	for name, value := range map[string]string{
		"authorization": "bearer " + signIn, "apns-topic": topic, "apns-push-type": kind, "apns-priority": priority,
		"apns-expiration": strconv.FormatInt(a.now().Add(keepFor).Unix(), 10), "apns-collapse-id": p.Replaces,
	} {
		if value != "" {
			req.Header.Set(name, value)
		}
	}
	res, err := a.http.Do(req)
	if err != nil {
		return fmt.Errorf("apns: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		return nil
	}
	var answer struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 4<<10)).Decode(&answer)
	if res.StatusCode == http.StatusGone || answer.Reason == "BadDeviceToken" {
		return fmt.Errorf("%w (apns: %s)", ErrGone, answer.Reason)
	}
	return fmt.Errorf("apns answered %d %s", res.StatusCode, answer.Reason)
}

// token is what we sign in to Apple with.
func (a *apns) token() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if a.signIn != "" && now.Sub(a.signedAt) < apnsSignInAge {
		return a.signIn, nil
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.ES256, Key: a.key},
		(&jose.SignerOptions{}).WithHeader("kid", a.c.KeyID),
	)
	if err != nil {
		return "", fmt.Errorf("apns: %w", err)
	}
	signed, err := jwt.Signed(signer).Claims(jwt.Claims{Issuer: a.c.TeamID, IssuedAt: jwt.NewNumericDate(now)}).Serialize()
	if err != nil {
		return "", fmt.Errorf("apns: %w", err)
	}
	a.signIn, a.signedAt = signed, now
	return signed, nil
}
