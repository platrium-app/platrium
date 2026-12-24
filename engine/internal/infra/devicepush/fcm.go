package devicepush

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/jwt"
)

const (
	fcmURL   = "https://fcm.googleapis.com"
	fcmScope = "https://www.googleapis.com/auth/firebase.messaging"
)

// FCMConfig is for Google's push service.
type FCMConfig struct {
	CredentialsFile string `env:"FCM_CREDENTIALS_FILE" help:"The JSON file with a service account of your Firebase project."`
}

type fcmDriver struct{ c FCMConfig }

func (fcmDriver) Shareable() bool { return true }

func (d fcmDriver) Check() []string {
	if d.c.CredentialsFile == "" {
		return []string{"FCM_CREDENTIALS_FILE is not set, and DEVICEPUSH_DRIVERS=fcm needs it."}
	}
	if _, err := readServiceAccount(d.c.CredentialsFile); err != nil {
		return []string{fmt.Sprintf("FCM_CREDENTIALS_FILE can't be used: %v.", err)}
	}
	return nil
}

func (d fcmDriver) Open(context.Context) (Sender, error) {
	account, err := readServiceAccount(d.c.CredentialsFile)
	if err != nil {
		return nil, err
	}
	sign := &jwt.Config{
		Email: account.Email, PrivateKey: []byte(account.PrivateKey), PrivateKeyID: account.KeyID,
		Scopes: []string{fcmScope}, TokenURL: account.TokenURL,
	}
	// It lives as long as the engine, and so does the client that signs in.
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Timeout: sendTimeout})
	client := sign.Client(ctx)
	client.Timeout = sendTimeout
	return &fcm{url: fcmURL + "/v1/projects/" + account.Project + "/messages:send", http: client}, nil
}

type serviceAccount struct {
	Project    string `json:"project_id"`
	Email      string `json:"client_email"`
	PrivateKey string `json:"private_key"`
	KeyID      string `json:"private_key_id"`
	TokenURL   string `json:"token_uri"`
}

func readServiceAccount(path string) (a serviceAccount, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, errors.New("it is not a JSON file")
	}
	if a.Project == "" || a.Email == "" || a.PrivateKey == "" || a.TokenURL == "" {
		return a, errors.New("it is not the key of a service account")
	}
	return a, nil
}

type fcm struct {
	url  string
	http *http.Client
}

func (*fcm) Transports() []Transport { return []Transport{FCM} }

func (f *fcm) Send(ctx context.Context, to Target, p Push) error {
	android := map[string]any{"priority": "NORMAL", "ttl": fmt.Sprintf("%.0fs", keepFor.Seconds())}
	if p.Replaces != "" {
		android["collapse_key"] = p.Replaces
	}
	message := map[string]any{"token": to.Token, "android": android}
	if len(p.Data) > 0 {
		message["data"] = p.Data
	}
	if p.Kind == Show {
		android["priority"] = "HIGH"
		message["notification"] = map[string]string{"title": p.Title, "body": p.Body}
	}
	raw, err := json.Marshal(map[string]any{"message": message})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := f.http.Do(req)
	if err != nil {
		return fmt.Errorf("fcm: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		return nil
	}
	var answer struct {
		Error struct {
			Status  string `json:"status"`
			Details []struct {
				Code string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&answer)
	code := answer.Error.Status
	for _, d := range answer.Error.Details {
		if d.Code != "" {
			code = d.Code
		}
	}
	// The second is a token of another Firebase project.
	if code == "UNREGISTERED" || code == "SENDER_ID_MISMATCH" {
		return fmt.Errorf("%w (fcm: %s)", ErrGone, code)
	}
	return fmt.Errorf("fcm answered %d %s", res.StatusCode, code)
}
