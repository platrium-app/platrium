package kvstore

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"maps"
	mathrand "math/rand/v2"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"platrium/internal/connectors/awscloud"
)

// DynamoDBConfig is the configuration of a table in Amazon DynamoDB.
type DynamoDBConfig struct {
	Table    string `env:"KV_DYNAMODB_TABLE" help:"The table in Amazon DynamoDB. The server creates it if there is none. Required with KV_BACKEND=dynamodb."`
	Region   string `env:"KV_DYNAMODB_REGION" help:"The AWS region of the table, such as eu-central-1. Required with KV_BACKEND=dynamodb. The server signs in to AWS with its role, or with AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY."`
	Endpoint string `env:"KV_DYNAMODB_ENDPOINT" help:"The address of DynamoDB, if it isn't the one at AWS. For DynamoDB Local, for example."`
}

// Attributes of an item. A key is split into two: DynamoDB keeps the items that share the
// first in one place and sorts them by the second.
const (
	attrPart = "part" // the namespace, and the first character of the ID
	attrID   = "id"
	attrBody = "body"
	attrRev  = "rev"  // another one after every write
	attrEnds = "ends" // when it expires, in seconds since 1970
)

const (
	// dynamoItems is how many items one transaction, or one request to read, may have.
	dynamoItems = 100
	// tablePatience is how long AWS may take to create a table.
	tablePatience = 2 * time.Minute
)

// idStarts is what the ID of a key can start with, in the order in which DynamoDB sorts.
// Each has a part of its own, so a namespace isn't all in one place, and a scan still
// finds everything in order. Chunks are spread over 16, since their IDs are hashes.
const idStarts = "-0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ_abcdefghijklmnopqrstuvwxyz"

var validTable = regexp.MustCompile(`^[a-zA-Z0-9_.-]{3,255}$`)

type dynamoDriver struct{ cfg DynamoDBConfig }

func (dynamoDriver) Shareable() bool { return true }

func (d dynamoDriver) Check() (problems []string) {
	if !validTable.MatchString(d.cfg.Table) {
		problems = append(problems, "KV_DYNAMODB_TABLE has to be 3 to 255 letters, digits, dots, dashes or underscores, and KV_BACKEND=dynamodb needs it.")
	}
	if err := (awscloud.Account{Region: d.cfg.Region}).Check(); err != nil {
		problems = append(problems, fmt.Sprintf("KV_DYNAMODB_REGION: %v.", err))
	}
	if d.cfg.Endpoint != "" {
		if u, err := url.Parse(d.cfg.Endpoint); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
			problems = append(problems, "KV_DYNAMODB_ENDPOINT is not an address that starts with http:// or https://.")
		}
	}
	return problems
}

func (d dynamoDriver) Open(ctx context.Context) (KVStore, error) {
	c, err := awscloud.Account{Region: d.cfg.Region, Endpoint: d.cfg.Endpoint}.Config(ctx)
	if err != nil {
		return nil, err
	}
	s := &DynamoDBStore{db: dynamodb.NewFromConfig(c), table: d.cfg.Table}
	if err := s.prepare(ctx); err != nil {
		return nil, fmt.Errorf("the table %s in DynamoDB can't be used: %w", s.table, awscloud.Explain(err))
	}
	return s, nil
}

// DynamoDBStore keeps everything in one table of Amazon DynamoDB.
type DynamoDBStore struct {
	db    *dynamodb.Client
	table string
}

var _ KVStore = (*DynamoDBStore)(nil)

// Close implements KVStore. There is nothing to close.
func (s *DynamoDBStore) Close() error { return nil }

// prepare creates the table if there is none, and makes sure that it is one of ours.
func (s *DynamoDBStore) prepare(ctx context.Context) error {
	describe := &dynamodb.DescribeTableInput{TableName: &s.table}
	out, err := s.db.DescribeTable(ctx, describe)
	if awscloud.Code(err) == "ResourceNotFoundException" {
		_, err = s.db.CreateTable(ctx, &dynamodb.CreateTableInput{
			TableName: &s.table, BillingMode: types.BillingModePayPerRequest, DeletionProtectionEnabled: aws.Bool(true),
			AttributeDefinitions: []types.AttributeDefinition{
				{AttributeName: aws.String(attrPart), AttributeType: types.ScalarAttributeTypeS},
				{AttributeName: aws.String(attrID), AttributeType: types.ScalarAttributeTypeS},
			},
			KeySchema: []types.KeySchemaElement{
				{AttributeName: aws.String(attrPart), KeyType: types.KeyTypeHash},
				{AttributeName: aws.String(attrID), KeyType: types.KeyTypeRange},
			},
		})
		// Another engine may be creating it right now.
		if err == nil || awscloud.Code(err) == "ResourceInUseException" {
			out, err = dynamodb.NewTableExistsWaiter(s.db, func(o *dynamodb.TableExistsWaiterOptions) {
				o.MinDelay = time.Second
			}).WaitForOutput(ctx, describe, tablePatience)
		}
	}
	if err != nil {
		return err
	}
	var key []string
	for _, k := range out.Table.KeySchema {
		key = append(key, aws.ToString(k.AttributeName))
	}
	if !slices.Equal(key, []string{attrPart, attrID}) {
		return errors.New("it belongs to something else")
	}

	ttl, err := s.db.DescribeTimeToLive(ctx, &dynamodb.DescribeTimeToLiveInput{TableName: &s.table})
	if err == nil && ttl.TimeToLiveDescription != nil && ttl.TimeToLiveDescription.TimeToLiveStatus == types.TimeToLiveStatusDisabled {
		_, err = s.db.UpdateTimeToLive(ctx, &dynamodb.UpdateTimeToLiveInput{
			TableName: &s.table, TimeToLiveSpecification: &types.TimeToLiveSpecification{AttributeName: aws.String(attrEnds), Enabled: aws.Bool(true)},
		})
	}
	if err != nil && !strings.Contains(err.Error(), "already enabled") {
		// Only wasted space: nothing that expired is ever returned.
		log.Printf("kv store: DynamoDB doesn't delete what expires in the table %s: %v", s.table, awscloud.Explain(err))
	}
	return nil
}

func partOf(ns Namespace, start byte) string { return string(ns) + ":" + string(start) }

func (k Key) dynamo() (map[string]types.AttributeValue, error) {
	if k.ID == "" || strings.IndexByte(idStarts, k.ID[0]) < 0 {
		return nil, fmt.Errorf("kvstore: the ID in %q has to start with a letter, a digit, a dash or an underscore", k)
	}
	return map[string]types.AttributeValue{attrPart: text(partOf(k.Namespace, k.ID[0])), attrID: text(k.ID)}, nil
}

func text(s string) types.AttributeValue { return &types.AttributeValueMemberS{Value: s} }

func textOf(v types.AttributeValue) string {
	s, _ := v.(*types.AttributeValueMemberS)
	if s == nil {
		return ""
	}
	return s.Value
}

// dynamoItem is what is known about a key.
type dynamoItem struct {
	rev   string // empty if there is no item
	value []byte // nil if there is none, or none any more
}

// parse reads an item. One that expired may still be there for days.
func parseItem(raw map[string]types.AttributeValue) dynamoItem {
	item := dynamoItem{rev: textOf(raw[attrRev])}
	if ends, ok := raw[attrEnds].(*types.AttributeValueMemberN); ok {
		if at, err := strconv.ParseInt(ends.Value, 10, 64); err != nil || at <= time.Now().Unix() {
			return item
		}
	}
	if body, ok := raw[attrBody].(*types.AttributeValueMemberB); ok {
		item.value = append([]byte{}, body.Value...)
	}
	return item
}

// read looks keys up. All get an entry.
func (s *DynamoDBStore) read(ctx context.Context, keys []Key) (map[Key]dynamoItem, error) {
	out := make(map[Key]dynamoItem, len(keys))
	for _, k := range keys {
		out[k] = dynamoItem{}
	}
	for batch := range slices.Chunk(slices.Collect(maps.Keys(out)), dynamoItems) {
		byID := make(map[string]Key, len(batch))
		ask := types.KeysAndAttributes{ConsistentRead: aws.Bool(true)}
		for _, k := range batch {
			raw, err := k.dynamo()
			if err != nil {
				return nil, err
			}
			ask.Keys = append(ask.Keys, raw)
			byID[k.String()] = k
		}
		for attempt := 1; len(ask.Keys) > 0; attempt++ {
			res, err := s.db.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{RequestItems: map[string]types.KeysAndAttributes{s.table: ask}})
			if err != nil {
				return nil, awscloud.Explain(err)
			}
			for _, raw := range res.Responses[s.table] {
				part, _, _ := strings.Cut(textOf(raw[attrPart]), ":")
				out[byID[part+":"+textOf(raw[attrID])]] = parseItem(raw)
			}
			// It leaves some out if there are too many bytes, or if it is busy.
			if ask.Keys = res.UnprocessedKeys[s.table].Keys; len(ask.Keys) > 0 {
				if attempt == maxAttempts {
					return nil, errors.New("DynamoDB is too busy")
				}
				if err := pause(ctx, attempt); err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}

// pause waits for a random time, so that those who collided don't do it again in step.
func pause(ctx context.Context, attempt int) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(mathrand.N(time.Duration(attempt) * 10 * time.Millisecond)):
		return nil
	}
}

// dynamoTx collects what a transaction reads and writes. DynamoDB gets all of it in one
// request at the end, and only does it if what was read is still the same.
type dynamoTx struct {
	ctx      context.Context
	s        *DynamoDBStore
	readOnly bool
	seen     map[Key]dynamoItem
	writes   map[Key]*dynamoWrite
}

type dynamoWrite struct {
	value []byte // nil deletes it
	ends  time.Time
}

func (t *dynamoTx) MultiGet(keys []Key) (map[string][]byte, error) {
	var unseen []Key
	for _, k := range keys {
		if _, ok := t.seen[k]; !ok && t.writes[k] == nil {
			unseen = append(unseen, k)
		}
	}
	found, err := t.s.read(t.ctx, unseen)
	if err != nil {
		return nil, err
	}
	maps.Copy(t.seen, found)
	out := make(map[string][]byte, len(keys))
	for _, k := range keys {
		value := t.seen[k].value
		if w := t.writes[k]; w != nil {
			value = w.value
		}
		if value != nil {
			out[k.ID] = slices.Clone(value)
		}
	}
	return out, nil
}

func (t *dynamoTx) Get(key Key) ([]byte, error) {
	found, err := t.MultiGet([]Key{key})
	if err != nil {
		return nil, err
	}
	value, ok := found[key.ID]
	if !ok {
		return nil, ErrNotFound
	}
	return value, nil
}

func (t *dynamoTx) write(key Key, w *dynamoWrite) error {
	if t.readOnly {
		return errors.New("kvstore: a read transaction can't write")
	}
	t.writes[key] = w
	return nil
}

func (t *dynamoTx) Set(key Key, value []byte, opts ...SetOption) error {
	var o SetOptions
	for _, opt := range opts {
		opt(&o)
	}
	w := &dynamoWrite{value: append([]byte{}, value...)}
	if o.TTL > 0 {
		w.ends = time.Now().Add(o.TTL)
	}
	return t.write(key, w)
}

func (t *dynamoTx) MultiSet(kvs map[Key][]byte, opts ...SetOption) error {
	for k, v := range kvs {
		if err := t.Set(k, v, opts...); err != nil {
			return err
		}
	}
	return nil
}

func (t *dynamoTx) Delete(key Key) error { return t.write(key, &dynamoWrite{}) }

func (t *dynamoTx) MultiDelete(keys []Key) error {
	for _, k := range keys {
		if err := t.Delete(k); err != nil {
			return err
		}
	}
	return nil
}

// commit returns the request that makes all changes, if nothing that was read changed.
func (t *dynamoTx) commit() (*dynamodb.TransactWriteItemsInput, error) {
	in := &dynamodb.TransactWriteItemsInput{}
	rev, table := rand.Text(), &t.s.table
	add := func(k Key, w *dynamoWrite) error {
		key, err := k.dynamo()
		if err != nil {
			return err
		}
		var condition *string
		var values map[string]types.AttributeValue
		if was, ok := t.seen[k]; ok && was.rev == "" {
			condition = aws.String("attribute_not_exists(" + attrID + ")")
		} else if ok {
			condition = aws.String(attrRev + " = :rev")
			values = map[string]types.AttributeValue{":rev": text(was.rev)}
		}
		var item types.TransactWriteItem
		switch {
		case w == nil:
			item.ConditionCheck = &types.ConditionCheck{TableName: table, Key: key, ConditionExpression: condition, ExpressionAttributeValues: values}
		case w.value == nil:
			item.Delete = &types.Delete{TableName: table, Key: key, ConditionExpression: condition, ExpressionAttributeValues: values}
		default:
			key[attrRev], key[attrBody] = text(rev), &types.AttributeValueMemberB{Value: w.value}
			if !w.ends.IsZero() {
				key[attrEnds] = &types.AttributeValueMemberN{Value: strconv.FormatInt(w.ends.Unix(), 10)}
			}
			item.Put = &types.Put{TableName: table, Item: key, ConditionExpression: condition, ExpressionAttributeValues: values}
		}
		in.TransactItems = append(in.TransactItems, item)
		return nil
	}
	for k, w := range t.writes {
		if err := add(k, w); err != nil {
			return nil, err
		}
	}
	for k := range t.seen {
		if t.writes[k] == nil {
			if err := add(k, nil); err != nil {
				return nil, err
			}
		}
	}
	if n := len(in.TransactItems); n > dynamoItems {
		return nil, fmt.Errorf("kvstore: a transaction can use at most %d keys in DynamoDB, not %d", dynamoItems, n)
	}
	return in, nil
}

// ReadTx implements KVStore.
func (s *DynamoDBStore) ReadTx(ctx context.Context, fn func(tx Tx) error) error {
	return fn(&dynamoTx{ctx: ctx, s: s, readOnly: true, seen: map[Key]dynamoItem{}})
}

// WriteTx implements KVStore.
func (s *DynamoDBStore) WriteTx(ctx context.Context, fn func(tx Tx) error) error {
	for attempt := 1; ; attempt++ {
		t := &dynamoTx{ctx: ctx, s: s, seen: map[Key]dynamoItem{}, writes: map[Key]*dynamoWrite{}}
		if err := fn(t); err != nil {
			return err
		}
		if len(t.writes) == 0 {
			return nil
		}
		in, err := t.commit()
		if err != nil {
			return err
		}
		// A request that is sent again, because the answer got lost, changes nothing twice.
		if _, err = s.db.TransactWriteItems(ctx, in); err == nil {
			return nil
		}
		if !collided(err) || attempt == maxAttempts {
			return awscloud.Explain(err)
		}
		if err := pause(ctx, attempt); err != nil {
			return err
		}
	}
}

// collided says whether a transaction failed only because of what others did meanwhile.
func collided(err error) bool {
	var canceled *types.TransactionCanceledException
	if !errors.As(err, &canceled) {
		return false
	}
	some := false
	for _, r := range canceled.CancellationReasons {
		switch aws.ToString(r.Code) {
		case "", "None":
		case "ConditionalCheckFailed", "TransactionConflict", "ThrottlingError", "ProvisionedThroughputExceeded":
			some = true
		default:
			return false
		}
	}
	return some
}

// Scan implements KVStore.
func (s *DynamoDBStore) Scan(ctx context.Context, ns Namespace, cursor string, limit int) (entries []Entry, next string, err error) {
	if limit < 1 {
		return nil, "", errLimit
	}
	for _, start := range []byte(idStarts) {
		if cursor != "" && start < cursor[0] {
			continue
		}
		in := &dynamodb.QueryInput{
			TableName: &s.table, ConsistentRead: aws.Bool(true),
			KeyConditionExpression:    aws.String(attrPart + " = :part"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":part": text(partOf(ns, start))},
		}
		if cursor != "" && start == cursor[0] {
			in.KeyConditionExpression = aws.String(*in.KeyConditionExpression + " AND " + attrID + " > :cursor")
			in.ExpressionAttributeValues[":cursor"] = text(cursor)
		}
		for {
			// One more says whether there is another page.
			in.Limit = aws.Int32(int32(min(limit-len(entries)+1, 1000)))
			page, err := s.db.Query(ctx, in)
			if err != nil {
				return nil, "", awscloud.Explain(err)
			}
			for _, raw := range page.Items {
				value := parseItem(raw).value
				if value == nil {
					continue
				}
				if len(entries) == limit {
					return entries, entries[limit-1].ID, nil
				}
				entries = append(entries, Entry{ID: textOf(raw[attrID]), Value: value})
			}
			if in.ExclusiveStartKey = page.LastEvaluatedKey; in.ExclusiveStartKey == nil {
				break
			}
		}
	}
	return entries, "", nil
}
