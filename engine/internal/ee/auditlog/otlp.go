//go:build ee

package auditlog

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"
	"google.golang.org/protobuf/proto"

	collector "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	logs "go.opentelemetry.io/proto/otlp/logs/v1"
	resource "go.opentelemetry.io/proto/otlp/resource/v1"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/build"
	"platrium/internal/framework/form"
)

// otlpSettings is what an administrator fills in.
type otlpSettings struct {
	Endpoint string `json:"endpoint" label:"Address" role:"place" example:"https://otlp.example.com/v1/logs" help:"Where it takes logs over HTTP. This usually ends in /v1/logs." info:"With http instead of https, the events and the secret aren't encrypted on their way."`
	Auth     string `json:"auth" label:"Authentication" kind:"choice" choices:"header=With a header,none=None" help:"How it knows that the events are from you."`
	Header   string `json:"header" label:"Header" if:"auth=header" example:"Authorization" help:"The name of the header."`
	Secret   string `json:"secret" label:"Value" kind:"secret" if:"auth=header" example:"Bearer abc123" help:"All of it, also a word such as Bearer or Basic in front."`
}

var otlpType = Type{
	Name: "otlp", Label: "OpenTelemetry", Description: "OTLP over HTTP. Grafana Loki, Elastic, Datadog and others take it directly, and an OpenTelemetry Collector passes it on to many more.",
	Fields: form.Of[otlpSettings](),
	open: func(client *http.Client, values map[string]string) (destination, error) {
		s := form.Into[otlpSettings](values)
		u, err := url.Parse(s.Endpoint)
		if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("%w: the address must look like https://otlp.example.com/v1/logs", apperr.ErrInvalid)
		}
		if s.Auth == "header" && (!httpguts.ValidHeaderFieldName(s.Header) || !httpguts.ValidHeaderFieldValue(s.Secret) || taken[http.CanonicalHeaderKey(s.Header)]) {
			return nil, fmt.Errorf("%w: this can't be sent as a header", apperr.ErrInvalid)
		}
		return otlp{client, s}, nil
	},
}

// taken are headers that belong to the request itself.
var taken = map[string]bool{"Host": true, "Content-Type": true, "Content-Length": true, "Transfer-Encoding": true, "Connection": true}

type otlp struct {
	client *http.Client
	otlpSettings
}

// maxAnswer is how much of an answer is read.
const maxAnswer = 64 << 10

func (o otlp) send(ctx context.Context, events []audit.Event) (lost int, err error) {
	body, err := proto.Marshal(otlpRequest(events))
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.Endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set("User-Agent", "Platrium")
	if o.Auth == "header" {
		req.Header.Set(o.Header, o.Secret)
	}
	res, err := o.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w (%w)", unreachable, err)
	}
	defer res.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	status := strings.TrimSpace(fmt.Sprintf("%d %s", res.StatusCode, http.StatusText(res.StatusCode)))
	switch res.StatusCode {
	case http.StatusOK, http.StatusAccepted, http.StatusNoContent:
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return 0, fmt.Errorf("%w (%w)", problem("It refused the events with "+status+"."), errRefused)
	case http.StatusUnauthorized, http.StatusForbidden:
		return 0, problem("It answered with " + status + ", so the authentication is probably wrong.")
	default:
		return 0, problem("It answered with " + status + ".")
	}
	// What isn't OTLP, such as a web page, has no such part.
	var said collector.ExportLogsServiceResponse
	if strings.HasPrefix(res.Header.Get("Content-Type"), "application/x-protobuf") && proto.Unmarshal(answer, &said) == nil {
		lost = int(min(max(said.GetPartialSuccess().GetRejectedLogRecords(), 0), int64(len(events))))
	}
	return lost, nil
}

func otlpRequest(events []audit.Event) *collector.ExportLogsServiceRequest {
	records := make([]*logs.LogRecord, len(events))
	for i, e := range events {
		records[i] = otlpRecord(e)
	}
	return &collector.ExportLogsServiceRequest{ResourceLogs: []*logs.ResourceLogs{{
		Resource: &resource.Resource{Attributes: attributes(map[string]string{"service.name": "platrium", "service.version": build.Version})},
		ScopeLogs: []*logs.ScopeLogs{{
			Scope: &common.InstrumentationScope{Name: "platrium.audit"}, LogRecords: records,
		}},
	}}}
}

func otlpRecord(e audit.Event) *logs.LogRecord {
	r := &logs.LogRecord{
		TimeUnixNano: uint64(e.Time.UnixNano()), ObservedTimeUnixNano: uint64(time.Now().UnixNano()),
		SeverityNumber: logs.SeverityNumber_SEVERITY_NUMBER_INFO, SeverityText: "INFO",
		EventName: string(e.Action), Body: text(e.Action.Title()),
	}
	if e.Outcome == audit.Refused || e.Outcome == audit.Failed {
		r.SeverityNumber, r.SeverityText = logs.SeverityNumber_SEVERITY_NUMBER_WARN, "WARN"
	}
	if id, err := hex.DecodeString(e.TraceID); err == nil && len(id) == 16 {
		r.TraceId = id
	}
	all := map[string]string{
		"log.record.uid": e.ID, "client.address": e.Address, "user_agent.original": e.Client,
		// Not everything that takes OTLP knows the name of an event.
		"platrium.action": string(e.Action), "platrium.outcome": string(e.Outcome), "platrium.reason": e.Reason,
		"platrium.organization.id": e.TenantID,
	}
	for name, p := range map[string]audit.Party{"actor": e.Actor, "credential": e.Credential, "item": e.Item} {
		all["platrium."+name+".type"], all["platrium."+name+".id"], all["platrium."+name+".name"] = p.Type, p.ID, p.Name
	}
	if e.Actor.Type == "user" {
		all["user.id"], all["user.email"] = e.Actor.ID, e.Actor.Name
	}
	for name, value := range e.Details {
		all["platrium.details."+name] = value
	}
	r.Attributes = attributes(all)
	return r
}

func text(s string) *common.AnyValue {
	return &common.AnyValue{Value: &common.AnyValue_StringValue{StringValue: s}}
}

// attributes leaves out those that are empty.
func attributes(values map[string]string) []*common.KeyValue {
	out := make([]*common.KeyValue, 0, len(values))
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if values[name] != "" {
			out = append(out, &common.KeyValue{Key: name, Value: text(values[name])})
		}
	}
	return out
}
