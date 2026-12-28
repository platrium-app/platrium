// Package config puts together the settings that the engine reads from its
// environment.
//
// Every package defines its own settings, next to the code that uses them, and
// gets them passed in. Nothing else reads the environment.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/caarlos0/env/v11"

	"platrium/internal/auth/protocol/oidc"
	"platrium/internal/clientaddr"
	"platrium/internal/cluster"
	"platrium/internal/connectors/redis"
	"platrium/internal/fsops"
	"platrium/internal/infra/db"
	"platrium/internal/infra/devicepush"
	"platrium/internal/infra/kvstore"
	"platrium/internal/infra/livebus"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/telemetry"
	"platrium/internal/restapi"
	"platrium/internal/safehttp"
	"platrium/internal/secrets"
	"platrium/internal/setup"
	"platrium/internal/workspace"
)

// DeploymentType is how many processes make up an installation.
type DeploymentType string

const (
	// Standalone is one engine process.
	Standalone DeploymentType = cluster.Standalone
	// Cluster is any number of processes that share their database and stores.
	Cluster DeploymentType = cluster.Clustered
)

// Config is every setting. A field with an `env` tag needs a `help` tag too.
type Config struct {
	Deployment DeploymentType `env:"PLATRIUM_DEPLOYMENT_TYPE" envDefault:"standalone" help:"standalone (one engine) or cluster (any number of engines and workers that share everything)."`
	AppURL     string         `env:"APP_URL,required,notEmpty" help:"The public address of Platrium, such as https://files.platrium.org."`
	Port       uint16         `env:"PORT" envDefault:"3000" help:"The port the engine listens on."`
	DevUIProxy string         `env:"DEV_UI_PROXY" envDefault:"http://localhost:5173" help:"Where the web app's dev server runs. Only used by development builds."`

	Secrets secrets.Config
	Redis   redisconn.Config
	DB      db.Config
	KV      kvstore.Config
	Storage storage.Config
	Queue   queue.Config
	Live    livebus.Config
	Push    devicepush.Config
	Trash   fsops.TrashConfig
	Auth    restapi.AuthConfig
	Setup   setup.Config

	Clients   clientaddr.Config
	Outbound  safehttp.Config
	Workspace workspace.Config
	Telemetry telemetry.Config
}

// Problems is everything that is wrong with the settings, one message each.
type Problems []string

func (p Problems) Error() string { return strings.Join(p, "\n") }

// Load reads the settings from the environment and checks them. The error is a
// Problems with all that is wrong, so that nobody has to fix one setting only to
// be told about the next.
func Load() (Config, error) { return load(env.ToMap(os.Environ())) }

func load(environment map[string]string) (Config, error) {
	var c Config
	var problems Problems
	if err := env.ParseWithOptions(&c, env.Options{Environment: environment}); err != nil {
		var all env.AggregateError
		if !errors.As(err, &all) {
			return Config{}, err
		}
		for _, e := range all.Errors {
			problems = append(problems, describe(e))
		}
	}

	if c.Deployment == Standalone && c.KV.Backend == "" {
		c.KV.Backend = "badger"
	}
	if c.Deployment == Standalone && c.Queue.Broker == "" {
		c.Queue.Broker = "memory"
	}
	if c.Deployment == Standalone && c.Live.Bus == "" {
		c.Live.Bus = "memory"
	}
	c.Queue.RedisURL = c.Redis.URL
	if c.Live.RedisURL == "" {
		c.Live.RedisURL = c.Redis.URL
	}
	if c.Redis.URL != "" || c.Deployment == Cluster {
		problems = append(problems, redisconn.Check("REDIS_URL", c.Redis.URL)...)
	}
	if c.AppURL != "" {
		if _, err := oidc.NewEndpoints(c.AppURL); err != nil {
			problems = append(problems, err.Error()+".")
		}
	}
	if u, err := url.Parse(c.DevUIProxy); err != nil || u.Host == "" {
		problems = append(problems, fmt.Sprintf("DEV_UI_PROXY=%s is not a valid URL.", c.DevUIProxy))
	}
	problems = append(problems, c.DB.Check()...)
	problems = append(problems, c.KV.Check()...)
	problems = append(problems, c.Queue.Check()...)
	problems = append(problems, c.Live.Check()...)
	problems = append(problems, c.Push.Check()...)
	problems = append(problems, c.Trash.Check()...)
	problems = append(problems, c.Clients.Check()...)
	problems = append(problems, c.Outbound.Check()...)
	problems = append(problems, c.Workspace.Check()...)
	problems = append(problems, c.Telemetry.Check()...)
	problems = append(problems, c.checkDeployment(parts(c))...)

	if len(problems) > 0 {
		// Parts that share a setting all report what is wrong with it.
		var once Problems
		for _, p := range problems {
			if !slices.Contains(once, p) {
				once = append(once, p)
			}
		}
		return Config{}, once
	}
	return c, nil
}

// describe words an error of the env library for somebody who sets variables and
// doesn't know our structs.
func describe(err error) string {
	var notSet env.VarIsNotSetError
	var empty env.EmptyVarError
	var parse env.ParseError
	switch {
	case errors.As(err, &notSet):
		return notSet.Key + " is not set."
	case errors.As(err, &empty):
		return empty.Key + " is empty."
	case errors.As(err, &parse):
		for _, f := range Fields() {
			if f.name == parse.Name {
				return fmt.Sprintf("%s has a value that can't be used: %v.", f.Env, parse.Err)
			}
		}
	}
	return err.Error()
}

// Field describes one setting.
type Field struct {
	Env      string
	Default  string
	Required bool
	Help     string
	name     string // of the Go field
}

// Fields lists every setting, in the order of the structs.
func Fields() []Field { return fields(reflect.TypeFor[Config]()) }

func fields(t reflect.Type) []Field {
	var out []Field
	for i := range t.NumField() {
		f := t.Field(i)
		tag, ok := f.Tag.Lookup("env")
		if !ok {
			if f.Type.Kind() == reflect.Struct {
				out = append(out, fields(f.Type)...)
			}
			continue
		}
		name, options, _ := strings.Cut(tag, ",")
		out = append(out, Field{
			Env: name, Default: f.Tag.Get("envDefault"), Help: f.Tag.Get("help"), name: f.Name,
			Required: strings.Contains(options, "required"),
		})
	}
	return out
}

// Usage is the text of --help.
func Usage() string {
	var b strings.Builder
	b.WriteString("Platrium's engine and worker. They are configured with environment variables:\n")
	for _, f := range Fields() {
		b.WriteString("\n  " + f.Env)
		switch {
		case f.Required:
			b.WriteString(" (required)")
		case f.Default != "":
			b.WriteString(" (default: " + f.Default + ")")
		}
		b.WriteString("\n      " + f.Help + "\n")
	}
	return b.String()
}
