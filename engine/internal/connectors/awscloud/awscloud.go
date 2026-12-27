// Package awscloud is what everything that talks to AWS has in common: how to sign in,
// and how to say what went wrong.
package awscloud

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/smithy-go"
)

// Keys is how to sign in to AWS. Without them, whatever the server was given is used,
// such as the role of the machine it runs on.
type Keys struct {
	ID     string `json:"access_key" label:"Access key ID" help:"The ID of an access key of an IAM user." example:"AKIAIOSFODNN7EXAMPLE" role:"key"`
	Secret string `json:"secret_key" label:"Secret access key" help:"AWS shows it once, when the access key is created." kind:"secret" role:"key"`
}

// Account is where to do something, and as whom. It is comparable.
type Account struct {
	Region string
	Keys   Keys
	// Endpoint replaces the address of AWS. Only tests have one.
	Endpoint string
}

var validRegion = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-\d+$`)

// Check returns what is wrong with an account, without contacting anybody.
func (a Account) Check() error {
	switch {
	case !validRegion.MatchString(a.Region):
		return fmt.Errorf("%q is not a region of AWS. One looks like eu-central-1", a.Region)
	case (a.Keys.ID == "") != (a.Keys.Secret == ""):
		return errors.New("the access key ID and the secret access key belong together: enter both or none")
	}
	return nil
}

// Config returns what the clients of AWS are made from.
func (a Account) Config(ctx context.Context) (aws.Config, error) {
	if err := a.Check(); err != nil {
		return aws.Config{}, err
	}
	client := awshttp.NewBuildableClient()
	if a.Keys.ID != "" {
		// Nothing on this machine that is meant for other programs may interfere.
		return a.at(aws.Config{
			Region: a.Region, HTTPClient: client,
			Credentials: aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(a.Keys.ID, a.Keys.Secret, "")),
		}), nil
	}
	c, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(a.Region), awsconfig.WithHTTPClient(client))
	if err != nil {
		return aws.Config{}, fmt.Errorf("the AWS settings of this server can't be read: %w", err)
	}
	return a.at(c), nil
}

func (a Account) at(c aws.Config) aws.Config {
	if a.Endpoint != "" {
		c.BaseEndpoint = &a.Endpoint
	}
	return c
}

// Code is the name that AWS gave an error, or empty.
func Code(err error) string {
	var api smithy.APIError
	if errors.As(err, &api) {
		return api.ErrorCode()
	}
	return ""
}

// Status is the HTTP status of an answer that was an error, or 0.
func Status(err error) int {
	var res *awshttp.ResponseError
	if errors.As(err, &res) {
		return res.HTTPStatusCode()
	}
	return 0
}

// Explain returns an error of AWS in words that an administrator can use. The one it is
// about stays inside.
func Explain(err error) error { return ExplainFrom("AWS", err) }

// ExplainFrom is Explain for a product with an API like that of AWS, which who names.
func ExplainFrom(who string, err error) error {
	if err == nil {
		return nil
	}
	var api smithy.APIError
	var signing *smithy.OperationError
	var sending *url.Error
	text := ""
	switch code := Code(err); {
	case code == "InvalidAccessKeyId" || code == "InvalidClientTokenId" || code == "UnrecognizedClientException":
		text = who + " doesn't know this access key"
	case code == "SignatureDoesNotMatch" || code == "InvalidSignatureException":
		text = "the secret access key doesn't fit the access key ID"
		if who != "AWS" {
			text += ", or a proxy in front of " + who + " changes requests"
		}
	case code == "ExpiredToken" || code == "ExpiredTokenException":
		text = "the keys have expired"
	case code == "RequestTimeTooSkewed":
		text = "the clock of this server is wrong"
	case errors.As(err, &api) && api.ErrorMessage() != "":
		text = who + " says: " + api.ErrorMessage()
	case Status(err) == 403:
		text = "the keys don't have the permission for this"
	case errors.Is(err, context.DeadlineExceeded):
		text = who + " didn't answer in time"
	case errors.As(err, &signing) && noKeys(err):
		text = "there are no keys, and this server has no AWS role"
	case errors.As(err, &sending):
		text = who + " can't be reached: " + sending.Err.Error()
	default:
		return err
	}
	return explained{text, err}
}

type explained struct {
	text string
	err  error
}

func (e explained) Error() string { return e.text }
func (e explained) Unwrap() error { return e.err }

func noKeys(err error) bool {
	return regexp.MustCompile(`(?i)(get identity|get credentials|refresh cached credentials|no EC2 IMDS role)`).MatchString(err.Error())
}

// Eventually calls do until it works, for as long as retry says that the error is one
// that goes away by itself. AWS takes a while until a change is known everywhere.
func Eventually(ctx context.Context, patience time.Duration, retry func(error) bool, do func() error) error {
	until := time.Now().Add(patience)
	for wait := 250 * time.Millisecond; ; wait = min(2*wait, 5*time.Second) {
		err := do()
		if err == nil || !retry(err) || time.Now().Add(wait).After(until) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
	}
}
