package verifiers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/onsi/gomega/format"
)

func TestParseUserTags(t *testing.T) {
	// Full cluster-shaped response with a value, a null deletion marker,
	// and a missing field.
	body := []byte(`{
		"id": "cluster-id",
		"aws": {"tags": {"keep": "value", "deleted": null}},
		"hypershift": {"enabled": true}
	}`)
	tags, err := parseUserTags(body, "aws")
	if err != nil {
		t.Fatalf("parseUserTags: %v", err)
	}
	if len(tags) != 1 || tags["keep"] != "value" {
		t.Errorf("expected {keep: value}, got %v", tags)
	}

	// Node-pool-shaped field.
	body = []byte(`{"aws_node_pool": {"tags": {"a": "1", "b": "2"}}}`)
	tags, err = parseUserTags(body, "aws_node_pool")
	if err != nil {
		t.Fatalf("parseUserTags (node pool): %v", err)
	}
	if len(tags) != 2 || tags["a"] != "1" || tags["b"] != "2" {
		t.Errorf("expected two tags, got %v", tags)
	}

	// Absent field yields an empty map, not an error.
	tags, err = parseUserTags([]byte(`{"id": "cluster-id"}`), "aws")
	if err != nil {
		t.Fatalf("parseUserTags (absent field): %v", err)
	}
	if len(tags) != 0 {
		t.Errorf("expected empty tags, got %v", tags)
	}
}

func TestTagsPatchBody(t *testing.T) {
	body, err := tagsPatchBody("aws", map[string]*string{
		"set":    aws.String("value"),
		"update": aws.String("new"),
		"delete": nil, // JSON null = delete the key
	})
	if err != nil {
		t.Fatalf("tagsPatchBody: %v", err)
	}
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("decoding patch body: %v", err)
	}
	var awsFields struct {
		Tags map[string]*string `json:"tags"`
	}
	if err := json.Unmarshal(parsed["aws"], &awsFields); err != nil {
		t.Fatalf("decoding aws field: %v", err)
	}
	if len(awsFields.Tags) != 3 {
		t.Fatalf("expected 3 tag changes, got %d", len(awsFields.Tags))
	}
	if awsFields.Tags["set"] == nil || *awsFields.Tags["set"] != "value" {
		t.Error(`expected set="value"`)
	}
	if awsFields.Tags["delete"] != nil {
		t.Error("expected delete=null")
	}

	// Node-pool field shape.
	body, err = tagsPatchBody("aws_node_pool", map[string]*string{"k": aws.String("v")})
	if err != nil {
		t.Fatalf("tagsPatchBody (node pool): %v", err)
	}
	if string(body) != `{"aws_node_pool":{"tags":{"k":"v"}}}` {
		t.Errorf("unexpected minimal body: %s", body)
	}
}

func TestRunningInstanceIDs(t *testing.T) {
	instances := []types.Instance{
		{InstanceId: aws.String("i-b"), State: &types.InstanceState{Name: types.InstanceStateNameRunning}},
		{InstanceId: aws.String("i-a"), State: &types.InstanceState{Name: types.InstanceStateNameRunning}},
		// Terminated instances stay in DescribeInstances results and must
		// not leak into the identity set.
		{InstanceId: aws.String("i-z"), State: &types.InstanceState{Name: types.InstanceStateNameTerminated}},
		{InstanceId: aws.String("i-z2"), State: &types.InstanceState{Name: types.InstanceStateNameShuttingDown}},
		{InstanceId: aws.String("i-z3")}, // no state at all
	}
	ids := RunningInstanceIDs(instances)
	if len(ids) != 2 || ids[0] != "i-a" || ids[1] != "i-b" {
		t.Errorf("expected sorted [i-a i-b], got %v", ids)
	}
}

func TestInstanceTagValue(t *testing.T) {
	instance := types.Instance{
		Tags: []types.Tag{
			{Key: aws.String("present"), Value: aws.String("value")},
			{Key: aws.String("empty"), Value: aws.String("")},
		},
	}
	if v, ok := InstanceTagValue(instance, "present"); !ok || v != "value" {
		t.Errorf(`expected present="value", got (%q, %t)`, v, ok)
	}
	if v, ok := InstanceTagValue(instance, "empty"); !ok || v != "" {
		t.Errorf("expected empty-but-present, got (%q, %t)", v, ok)
	}
	if _, ok := InstanceTagValue(instance, "absent"); ok {
		t.Error("expected absent tag to report !ok")
	}
}

func TestSupportsUserTagEdits(t *testing.T) {
	cases := map[string]bool{
		"4.19.0-rc.4":   false,
		"4.20.0-0.a":    true,
		"4.20.0-rc.1":   true,
		"4.21.3":        true,
		"5.0.4":         true,
		"5.1.0-ec.2":    true,
		"garbage":       false,
		"4":             false,
		"not.a.version": false,
	}
	for version, want := range cases {
		if got := SupportsUserTagEdits(version); got != want {
			t.Errorf("SupportsUserTagEdits(%q) = %t, want %t", version, got, want)
		}
	}
}

// Values that must never reach a public CI log. They are synthetic, but
// they stand for the customer identifiers, the tag data and the service
// prose a real tag PATCH failure carries.
const (
	secretClusterID = "2fqcitc2jsf1g8t5p1t8c7kdgh5vb1lm"
	secretPoolID    = "workers-abc123"
	secretTagKey    = "customer-cost-center"
	secretTagValue  = "acme-finance-4417"
	secretReason    = "Tag key '" + secretTagKey + "' is not allowed on cluster " + secretClusterID

	// wellFormedOperationID is a correlation identifier in the exact shape
	// pkg/reporting's allowlist accepts. It is listed here because a tag
	// diagnostic must omit the operation ID even when it is well formed:
	// the published clusters_mgmt v1 error schema does not define the
	// field, and the SDK leaves its content to the serving deployment, so
	// no contract says what a conforming value may carry.
	wellFormedOperationID = "1234567890"
)

// fullErrorBody is a complete OCM error document: the one publishable
// identifier next to the fields that must stay out of the log.
var fullErrorBody = []byte(`{
	"kind": "Error",
	"id": "400",
	"href": "/api/clusters_mgmt/v1/errors/400",
	"code": "CLUSTERS-MGMT-400",
	"reason": "` + secretReason + `",
	"operation_id": "` + wellFormedOperationID + `",
	"details": {"tags": {"` + secretTagKey + `": "` + secretTagValue + `"}}
}`)

// timeoutError is a synthetic net.Error reporting a timeout, standing in
// for a transport timeout surfaced by SendContext.
type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

var _ net.Error = timeoutError{}

// sendError builds the error shape SendContext actually returns when
// Connection.RoundTrip fails: the HTTP client's *url.Error, whose text
// embeds the request route and therefore the cluster and node pool IDs.
// Only the route matters to these tests — what must not reach a log are
// the identifiers it carries — so the fixture names no host.
func sendError(cause error) error {
	return &url.Error{
		Op:  "Patch",
		URL: clustersMgmtPath + secretClusterID + "/node_pools/" + secretPoolID,
		Err: cause,
	}
}

// forbiddenInDiagnostics lists the substrings a tag PATCH diagnostic must
// never contain: the synthetic customer identifiers and tag data above, the
// service's prose, the field names of the error document that carries them,
// and the operation ID in both its value and its field name — it is omitted
// unconditionally, so a well-formed one must not appear either.
var forbiddenInDiagnostics = []string{
	secretClusterID,
	secretPoolID,
	secretTagKey,
	secretTagValue,
	secretReason,
	wellFormedOperationID,
	"not allowed",
	"href",
	"details",
	"reason",
	"operation_id",
	"i/o timeout",
}

// sensitiveContentIn renders an error the three ways CI can print it and
// returns a description of every forbidden substring it finds. Error() alone
// is not enough: Ginkgo prints a failed assertion through Gomega's
// format.Object, which also walks the error's unexported fields by
// reflection, so a retained transport error would reach the log without ever
// appearing in Error().
func sensitiveContentIn(err error) []string {
	renderings := []struct {
		name  string
		value string
	}{
		{"Error()", err.Error()},
		{"format.Object", format.Object(err, 1)},
		{"%#v", fmt.Sprintf("%#v", err)},
	}
	var leaks []string
	for _, forbidden := range forbiddenInDiagnostics {
		for _, rendering := range renderings {
			if strings.Contains(rendering.value, forbidden) {
				leaks = append(leaks, fmt.Sprintf("%s leaked %q: %s",
					rendering.name, forbidden, rendering.value))
			}
		}
	}
	return leaks
}

func assertNoSensitiveContent(t *testing.T, err error) {
	t.Helper()
	for _, leak := range sensitiveContentIn(err) {
		t.Error(leak)
	}
}

// TestSensitiveContentDetection is the negative control for every
// assertNoSensitiveContent call: it pins that the detector does fire on the
// unredacted SDK send error, so a green redaction test means the diagnostic
// is clean rather than the check being vacuous.
func TestSensitiveContentDetection(t *testing.T) {
	// Every forbidden substring must be one the detector can actually see,
	// so that dropping any single entry weakens a real check.
	for _, forbidden := range forbiddenInDiagnostics {
		leaks := sensitiveContentIn(errors.New("leaking " + forbidden))
		if len(leaks) == 0 {
			t.Errorf("the detector does not fire on %q", forbidden)
		}
	}

	// The raw SDK send error leaks the customer identifiers through Error()
	// alone.
	raw := fmt.Errorf("updating AWS tags: %w", sendError(timeoutError{}))
	if len(sensitiveContentIn(raw)) == 0 {
		t.Error("expected the raw send error to be reported as leaking")
	}

	// An error that redacts Error() but retains the send error still leaks
	// through Gomega's reflective rendering, which is the trap this file's
	// diagnostics are built to avoid.
	hidden := fmt.Errorf("updating AWS tags: HTTP 500 [%w]", wrapSilently{sendError(timeoutError{})})
	if strings.Contains(hidden.Error(), secretClusterID) {
		t.Fatal("the hidden-leak fixture must not expose the cluster ID through Error()")
	}
	if len(sensitiveContentIn(hidden)) == 0 {
		t.Error("expected a wrapped-but-unprinted send error to be reported as leaking")
	}
}

// wrapSilently hides its cause from Error() while keeping it reachable by
// reflection, modelling the error type a well-meaning redaction would
// produce.
type wrapSilently struct{ cause error }

func (wrapSilently) Error() string { return "redacted" }
func (w wrapSilently) Unwrap() error {
	return w.cause
}

func TestTagPatchOutcomeSuccess(t *testing.T) {
	// Every status that used to be a success stays one: the diagnostics
	// change must not turn a passing PATCH into a failure.
	for _, status := range []int{200, 201, 202, 204, 301, 399} {
		for _, target := range []tagPatchTarget{clusterTagTarget, nodePoolTagTarget} {
			if err := tagPatchOutcome(target, status, fullErrorBody, nil); err != nil {
				t.Errorf("%s status %d: expected success, got %v", target.label, status, err)
			}
		}
	}
}

func TestTagPatchOutcomeHTTPError(t *testing.T) {
	// The documented error code is published; everything else in the
	// body, including the operation ID, is dropped.
	cases := []struct {
		name   string
		target tagPatchTarget
		want   string
	}{
		{
			name:   "cluster",
			target: clusterTagTarget,
			want: "updating cluster AWS tags: unexpected OCM API response: " +
				"endpoint=/api/clusters_mgmt/v1/clusters/- status=400 " +
				"code=CLUSTERS-MGMT-400",
		},
		{
			name:   "node pool",
			target: nodePoolTagTarget,
			want: "updating node pool AWS tags: unexpected OCM API response: " +
				"endpoint=/api/clusters_mgmt/v1/clusters/-/node_pools/- status=400 " +
				"code=CLUSTERS-MGMT-400",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tagPatchOutcome(tc.target, 400, fullErrorBody, nil)
			if err == nil {
				t.Fatal("expected an error for HTTP 400")
			}
			if err.Error() != tc.want {
				t.Errorf("got %q, want %q", err.Error(), tc.want)
			}
			assertNoSensitiveContent(t, err)
		})
	}
	// The two PATCH routes are distinguishable from the message alone.
	if cases[0].want == cases[1].want {
		t.Error("cluster and node pool failures render identically")
	}
}

func TestTagPatchOutcomeMissingOrMalformedMetadata(t *testing.T) {
	// Each body either omits the publishable error code or carries it in a
	// shape pkg/reporting does not accept. All must fail closed to the
	// status alone, with the code reported as unavailable.
	//
	// pkg/reporting owns the allowlists and tests them exhaustively. These
	// cases pin the contract this function depends on — that a body which
	// is absent, unparseable or prose-bearing yields no code — not the
	// parser behind it.
	cases := []struct {
		name string
		body string
	}{
		{"empty body", ``},
		{"not JSON", `<html><body>502 Bad Gateway</body></html>`},
		{"truncated JSON", `{"code": "CLUSTERS-MGMT-400"`},
		{"JSON array", `["CLUSTERS-MGMT-400"]`},
		{"no error fields", `{"kind": "Error", "reason": "` + secretReason + `"}`},
		{"empty fields", `{"code": "", "operation_id": ""}`},
		{"code not a string", `{"code": 400, "operation_id": 17}`},
		{"code lower case", `{"code": "clusters-mgmt-400"}`},
		{"code with prose", `{"code": "CLUSTERS-MGMT-400: ` + secretReason + `"}`},
		{"operation_id prose", `{"operation_id": "` + secretReason + `"}`},
		{"operation_id newline", "{\"operation_id\": \"12\\n34\"}"},
		{"operation_id path", `{"operation_id": "/api/clusters_mgmt/v1/clusters/` + secretClusterID + `"}`},
	}
	const want = "updating node pool AWS tags: unexpected OCM API response: " +
		"endpoint=/api/clusters_mgmt/v1/clusters/-/node_pools/- status=500 " +
		"code=unavailable"
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tagPatchOutcome(nodePoolTagTarget, 500, []byte(tc.body), nil)
			if err == nil {
				t.Fatal("expected an error for HTTP 500")
			}
			if err.Error() != want {
				t.Errorf("expected a fail-closed diagnostic, got %q", err.Error())
			}
			assertNoSensitiveContent(t, err)
		})
	}
}

func TestTagPatchOutcomePartialMetadata(t *testing.T) {
	// Publish the allowlisted code and nothing else, whether or not the
	// body also carries an operation ID.
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "code only",
			body: `{"code": "CLUSTERS-MGMT-409", "reason": "` + secretReason + `"}`,
			want: "code=CLUSTERS-MGMT-409",
		},
		{
			// A well-formed operation ID is still omitted: there is no
			// code to publish, so the diagnostic falls back to the status.
			name: "well-formed operation_id only",
			body: `{"operation_id": "` + wellFormedOperationID + `", "reason": "` + secretReason + `"}`,
			want: "code=unavailable",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tagPatchOutcome(clusterTagTarget, 409, []byte(tc.body), nil)
			if err == nil {
				t.Fatal("expected an error for HTTP 409")
			}
			if !strings.HasSuffix(err.Error(), tc.want) {
				t.Errorf("got %q, want it to end with %q", err.Error(), tc.want)
			}
			assertNoSensitiveContent(t, err)
		})
	}
}

func TestTagPatchOutcomeSendError(t *testing.T) {
	// SendContext returns a nil response — hence status 0 here — whenever
	// Connection.RoundTrip fails, so only the static endpoint and a fixed
	// failure class remain reportable.
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"canceled", sendError(context.Canceled), "failure=context-canceled"},
		{"deadline exceeded", sendError(context.DeadlineExceeded), "failure=context-deadline-exceeded"},
		{"timeout", sendError(timeoutError{}), "failure=timeout"},
		{"dns", sendError(&net.DNSError{Err: "no such host", Name: "api.openshift.com"}), "failure=dns"},
		{
			// A non-JSON response reaches SendContext as a plain error whose
			// text quotes the response body, and with no status at all.
			name: "non-JSON response body",
			err: sendError(errors.New("expected response content type 'application/json' but " +
				"received 'text/html' and content '<html>" + secretReason + "</html>'")),
			want: "failure=unclassified",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tagPatchOutcome(clusterTagTarget, 0, nil, tc.err)
			if err == nil {
				t.Fatal("expected an error for a failed send")
			}
			want := "updating cluster AWS tags: OCM API request failed before a response was " +
				"received: endpoint=/api/clusters_mgmt/v1/clusters/- " + tc.want
			if err.Error() != want {
				t.Errorf("got %q, want %q", err.Error(), want)
			}
			assertNoSensitiveContent(t, err)
		})
	}
}

func TestTagPatchOutcomeBodyReadError(t *testing.T) {
	// SendContext returns a response and an error together when the status
	// line arrived but the body could not be read. The status is the only
	// trustworthy signal and it must survive — including when it is a 2xx,
	// which a truncated read still has to report as a failure.
	cases := []struct {
		name   string
		status int
	}{
		{"server error", 502},
		{"success status, truncated body", 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tagPatchOutcome(nodePoolTagTarget, tc.status, []byte(`{"code": "CLUSTERS-M`),
				fmt.Errorf("reading response: %w", timeoutError{}))
			if err == nil {
				t.Fatal("expected an error for an unreadable body")
			}
			want := fmt.Sprintf("updating node pool AWS tags: response body could not be read; "+
				"unexpected OCM API response: endpoint=/api/clusters_mgmt/v1/clusters/-/node_pools/- "+
				"status=%d code=unavailable", tc.status)
			if err.Error() != want {
				t.Errorf("got %q, want %q", err.Error(), want)
			}
			assertNoSensitiveContent(t, err)
		})
	}
}

// routeSegments are the only path segments a tag PATCH endpoint may name,
// beyond the "-" that stands in for an elided identifier.
var routeSegments = map[string]bool{
	"api": true, "clusters_mgmt": true, "v1": true, "clusters": true, "node_pools": true,
}

func TestTagPatchTargetsAreStatic(t *testing.T) {
	// The labels and endpoints are the only caller-supplied strings in a
	// diagnostic, so they must stay free of identifiers and of anything
	// pkg/reporting would reject.
	//
	// pkg/reporting's endpoint allowlist bounds shape, not content: a real
	// cluster ID is alphanumeric and short enough to pass it unchanged, and
	// that package documents the redaction as the caller's contract. This is
	// the caller, so the contract is enforced here — segment by segment, so
	// that inlining a live path into either endpoint fails the build's tests
	// rather than reaching a public CI log.
	for _, target := range []tagPatchTarget{clusterTagTarget, nodePoolTagTarget} {
		t.Run(target.label, func(t *testing.T) {
			if target.label == "" || target.endpoint == "" {
				t.Fatal("target label and endpoint must both be set")
			}
			if !strings.HasPrefix(target.endpoint, "/") {
				t.Fatalf("endpoint %q must be an absolute route", target.endpoint)
			}
			for _, segment := range strings.Split(strings.TrimPrefix(target.endpoint, "/"), "/") {
				if segment == "-" {
					continue // the placeholder for an elided identifier
				}
				if !routeSegments[segment] {
					t.Errorf("endpoint %q contains segment %q, which is neither a fixed "+
						"route word nor the \"-\" identifier placeholder",
						target.endpoint, segment)
				}
			}
			failure := tagPatchOutcome(target, 500, nil, nil)
			if failure == nil {
				t.Fatal("expected an error for HTTP 500")
			}
			if !strings.Contains(failure.Error(), "endpoint="+target.endpoint) {
				t.Errorf("endpoint %q was rejected by the diagnostics allowlist: %s",
					target.endpoint, failure.Error())
			}
			if !strings.HasPrefix(failure.Error(), "updating "+target.label+" AWS tags: ") {
				t.Errorf("unexpected target label in %q", failure.Error())
			}
		})
	}
	if clusterTagTarget.endpoint == nodePoolTagTarget.endpoint {
		t.Error("the two PATCH routes must report distinct endpoints")
	}
	if clusterTagTarget.label == nodePoolTagTarget.label {
		t.Error("the two PATCH routes must report distinct labels")
	}
}
