package verifiers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	sdk "github.com/openshift-online/ocm-sdk-go"
	cmv1 "github.com/openshift-online/ocm-sdk-go/clustersmgmt/v1"
)

// Log-forwarding row of the ROSAENG-308 provision x validate matrix (ROSAENG-76366).
// HCP control-plane (audit) log forwarding is a Red Hat-managed forwarder outside
// the cluster, configured through OCM with `rosa create log-forwarder` and shipping
// to a customer-owned CloudWatch log group or S3 bucket. Audit records are carried
// by the "api" log group (kube-apiserver, openshift-apiserver,
// openshift-oauth-apiserver, oauth-openshift, audit-webhook, validation-webhook,
// packageserver). This is NOT ClusterLogForwarder on the guest cluster, which only
// covers workload logs.

// AuditBearingApplications are the applications of the "api" log group whose logs
// carry Kubernetes audit records.
var AuditBearingApplications = []string{
	"kube-apiserver",
	"openshift-apiserver",
	"openshift-oauth-apiserver",
	"oauth-openshift",
	"audit-webhook",
	"validation-webhook",
	"packageserver",
}

// ListLogForwarders lists the control-plane log forwarders of a cluster via the
// OCM API (the service-side view behind `rosa list log-forwarder`).
func ListLogForwarders(ctx context.Context, conn *sdk.Connection, clusterID string) ([]*cmv1.LogForwarder, error) {
	resp, err := conn.ClustersMgmt().V1().Clusters().Cluster(clusterID).
		ControlPlane().LogForwarders().List().SendContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing control-plane log forwarders for cluster %s: %w", clusterID, err)
	}
	list := resp.Items()
	if list == nil {
		return nil, nil
	}
	return list.Slice(), nil
}

// FindCloudWatchLogForwarder returns the forwarder with a CloudWatch destination
// that selects the audit-bearing "api" log group. When expectedLogGroup is not
// empty, the configured log group must match it. Multiple forwarders are
// supported, so every CloudWatch candidate is examined before rejecting the
// configuration: a non-audit forwarder ahead of a valid one must not fail the
// search.
func FindCloudWatchLogForwarder(forwarders []*cmv1.LogForwarder, expectedLogGroup string) (*cmv1.LogForwarder, error) {
	var cloudWatchForwarders []*cmv1.LogForwarder
	for _, fw := range forwarders {
		if fw.Cloudwatch() != nil && !fw.Cloudwatch().Empty() {
			cloudWatchForwarders = append(cloudWatchForwarders, fw)
		}
	}
	if len(cloudWatchForwarders) == 0 {
		return nil, fmt.Errorf("no control-plane log forwarder with a CloudWatch destination found " +
			"(run rosa create log-forwarder with a cloudwatch config selecting the \"api\" group)")
	}

	for _, fw := range cloudWatchForwarders {
		if !forwardsAuditLogs(fw) {
			continue
		}
		if expectedLogGroup != "" && fw.Cloudwatch().LogGroupName() != expectedLogGroup {
			continue
		}
		return fw, nil
	}

	// No candidate matched: describe every CloudWatch forwarder so the failure
	// names the actual selections and destinations.
	var found []string
	for _, fw := range cloudWatchForwarders {
		found = append(found, fmt.Sprintf("%s (groups: %v, applications: %v, log group: %q)",
			fw.ID(), ForwarderGroupIDs(fw), fw.Applications(), fw.Cloudwatch().LogGroupName()))
	}
	if expectedLogGroup != "" {
		return nil, fmt.Errorf("no CloudWatch log forwarder selects the audit-bearing \"api\" log group "+
			"and targets log group %q; found: %s", expectedLogGroup, strings.Join(found, "; "))
	}
	return nil, fmt.Errorf("no CloudWatch log forwarder selects the audit-bearing \"api\" log group or "+
		"any audit-bearing application; found: %s", strings.Join(found, "; "))
}

// forwardsAuditLogs reports whether the forwarder selects the "api" log group or
// any of the audit-bearing applications directly.
func forwardsAuditLogs(fw *cmv1.LogForwarder) bool {
	for _, group := range fw.Groups() {
		if group != nil && group.ID() == "api" {
			return true
		}
	}
	for _, app := range fw.Applications() {
		if slices.Contains(AuditBearingApplications, app) {
			return true
		}
	}
	return false
}

// ForwarderGroupIDs returns the IDs of the log groups a forwarder selects, for
// reporting.
func ForwarderGroupIDs(fw *cmv1.LogForwarder) []string {
	ids := make([]string, 0, len(fw.Groups()))
	for _, g := range fw.Groups() {
		if g != nil {
			ids = append(ids, g.ID())
		}
	}
	return ids
}

// LogGroupApplications maps each supported control-plane log group to the
// applications the product documentation lists for it. Selecting a group
// collects all of its applications, and the forwarder status reports the
// applications the service actually resolved — the per-group validation signal.
// Keys are normalized group IDs (see normalizeGroupID): the API reports "api"
// but other group names contain spaces ("controller manager").
var LogGroupApplications = map[string][]string{
	"api": {
		"audit-webhook", "kube-apiserver", "oauth-openshift", "openshift-apiserver",
		"openshift-oauth-apiserver", "packageserver", "validation-webhook",
	},
	"authentication": {
		"ignition-server", "konnectivity-agent",
	},
	"controllermanager": {
		"aws-ebs-csi-driver-controller", "capi-provider-controller-manager", "catalog-operator",
		"cloud-controller-manager", "cloud-credential-operator", "cloud-network-config-controller",
		"cluster-network-operator", "cluster-node-tuning-operator", "cluster-policy-controller",
		"cluster-version-operator", "control-plane-operator", "control-plane-pki-operator",
		"csi-snapshot-controller-operator", "csi-snapshot-controller", "dns-operator",
		"hosted-cluster-config-operator", "ingress-operator", "kube-controller-manager",
		"machine-approver", "multus-admission-controller", "network-node-identity",
		"olm-operator", "openshift-controller-manager", "openshift-route-controller-manager",
		"ovnkube-control-plane",
	},
	"scheduler": {
		"kube-scheduler",
	},
	"autoscaling": {
		"karpenter", "karpenter-operator",
	},
}

// normalizeGroupID folds a log group name to a stable key so that "controller
// manager", "controller-manager" and "controller_manager" all match.
func normalizeGroupID(id string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(id) {
		switch r {
		case ' ', '-', '_':
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// AppStreamPrefixes maps application names to the CloudWatch log-stream name
// prefixes they deliver under. Streams in the destination are named after the
// producing pod (<deployment>-<replicaset-hash>-<pod-hash>, observed live);
// for most applications the deployment name equals the application name, but
// a few differ.
var AppStreamPrefixes = map[string][]string{
	"capi-provider-controller-manager": {"capi-provider-"},
	"cloud-controller-manager":         {"aws-cloud-controller-manager-", "cloud-controller-manager-"},
}

// appStreamPrefixes returns the stream-name prefixes an application delivers
// under (its own name by default).
func appStreamPrefixes(app string) []string {
	if prefixes, ok := AppStreamPrefixes[app]; ok {
		return prefixes
	}
	return []string{app + "-"}
}

// StreamInventory is the delivery evidence from the CloudWatch destination:
// every log stream in the log group and the time of its last event.
type StreamInventory struct {
	LastEvent map[string]time.Time
}

// appStreams returns the streams an application delivers under.
func (inv *StreamInventory) appStreams(app string) []string {
	var streams []string
	for _, prefix := range appStreamPrefixes(app) {
		for name, last := range inv.LastEvent {
			if strings.HasPrefix(name, prefix) {
				streams = append(streams, fmt.Sprintf("%s (last event %s)", name, last.UTC().Format(time.RFC3339)))
			}
		}
	}
	return streams
}

// appFresh reports whether the application delivered an event at or after
// notBefore.
func (inv *StreamInventory) appFresh(app string, notBefore time.Time) bool {
	for _, prefix := range appStreamPrefixes(app) {
		for name, last := range inv.LastEvent {
			if strings.HasPrefix(name, prefix) && !last.Before(notBefore) {
				return true
			}
		}
	}
	return false
}

// EvaluateGroupDelivery checks, from a stream inventory, that every log group
// configured on the forwarder has at least one application delivering events
// at or after notBefore — the per-group delivery contract (log forwarding is
// not only the audit-bearing "api" group: every forwarded type must actually
// arrive). It returns whether the contract holds and a human-readable
// per-group report for diagnostics.
func EvaluateGroupDelivery(inv *StreamInventory, fw *cmv1.LogForwarder, notBefore time.Time) (bool, string) {
	if len(fw.Groups()) == 0 {
		// Application-selected forwarder: evaluate the audit-bearing
		// applications as one group.
		return evaluateGroupDelivery(inv, "audit-bearing applications", AuditBearingApplications, notBefore)
	}

	var report strings.Builder
	ok := true
	for _, group := range fw.Groups() {
		if group == nil || group.ID() == "" {
			continue
		}
		groupOK, groupReport := evaluateGroupDelivery(inv, group.ID(), nil, notBefore)
		report.WriteString(groupReport)
		if !groupOK {
			ok = false
		}
	}
	return ok, report.String()
}

// ProducerOptionalGroups lists log groups whose applications do not run on
// every cluster, so the group cannot be expected to deliver there. Currently
// "autoscaling": its karpenter applications only run on karpenter-provisioned
// control planes, while rosa-CLI-provisioned HCP clusters use the CAPI
// MachinePool path (verified: no karpenter pods on staging MCs, and no
// karpenter streams in a live destination despite both applications being
// resolved). When NONE of such a group's applications has a stream at all the
// group is reported as not asserted — absence of a producer is not a delivery
// failure; a present-but-stale stream still fails.
var ProducerOptionalGroups = map[string]bool{
	"autoscaling": true,
}

// evaluateGroupDelivery evaluates one log group. When applications is nil the
// group's documented applications are used; an unknown group (newer than the
// mapping) passes when any stream is delivering.
func evaluateGroupDelivery(inv *StreamInventory, groupID string, applications []string, notBefore time.Time) (bool, string) {
	known := true
	if applications == nil {
		applications, known = LogGroupApplications[normalizeGroupID(groupID)]
	}
	if !known {
		delivering := len(inv.LastEvent) > 0
		return delivering, fmt.Sprintf("group %q: not in the application mapping; any fresh stream required (%s)\n",
			groupID, map[bool]string{true: "delivering", false: "NOT delivering"}[delivering])
	}

	groupFresh := false
	anyStream := false
	var lines []string
	for _, app := range applications {
		fresh := inv.appFresh(app, notBefore)
		hasStream := len(inv.appStreams(app)) > 0
		groupFresh = groupFresh || fresh
		anyStream = anyStream || hasStream
		state := "no stream"
		if hasStream {
			if fresh {
				state = "fresh"
			} else {
				state = "stale"
			}
		}
		lines = append(lines, fmt.Sprintf("  %s: %s", app, state))
	}

	if !groupFresh && !anyStream && ProducerOptionalGroups[normalizeGroupID(groupID)] {
		return true, fmt.Sprintf("group %q: not asserted — none of its applications has a stream, and its "+
			"workloads do not run on every cluster (karpenter provisioning only)\n%s\n", groupID,
			strings.Join(lines, "\n"))
	}
	return groupFresh, fmt.Sprintf("group %q: %s\n%s\n", groupID,
		map[bool]string{true: "delivering", false: "NOT delivering"}[groupFresh],
		strings.Join(lines, "\n"))
}

// VerifyGroupDelivery polls the CloudWatch destination until every log group
// configured on the forwarder is delivering events (a log stream named after
// one of the group's applications, with a last event at or after notBefore),
// or the timeout expires. The per-group report is returned in the error on
// failure so the failure names exactly which applications delivered.
func VerifyGroupDelivery(ctx context.Context, client *cloudwatchlogs.Client,
	fw *cmv1.LogForwarder, logGroup string, notBefore time.Time, timeout time.Duration,
) error {
	deadline := time.Now().Add(timeout)
	for {
		inv, err := describeStreamInventory(ctx, client, logGroup)
		if err != nil {
			return fmt.Errorf("describing CloudWatch log streams in %s: %w", logGroup, err)
		}
		if ok, report := EvaluateGroupDelivery(inv, fw, notBefore); ok {
			return nil
		} else if time.Now().After(deadline) {
			return fmt.Errorf("not every forwarded log group is delivering to CloudWatch log group %s within %s:\n%s",
				logGroup, timeout, report)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(30 * time.Second):
		}
	}
}

// describeStreamInventory lists every log stream in a CloudWatch log group
// with its last event time, following pagination.
func describeStreamInventory(ctx context.Context, client *cloudwatchlogs.Client,
	logGroup string,
) (*StreamInventory, error) {
	inv := &StreamInventory{LastEvent: map[string]time.Time{}}
	var nextToken *string

	const maxPages = 20
	for range maxPages {
		resp, err := client.DescribeLogStreams(ctx, &cloudwatchlogs.DescribeLogStreamsInput{
			LogGroupName: &logGroup,
			NextToken:    nextToken,
		})
		if err != nil {
			return nil, err
		}
		for _, stream := range resp.LogStreams {
			if stream.LogStreamName == nil {
				continue
			}
			last := time.Time{}
			if stream.LastEventTimestamp != nil {
				last = time.UnixMilli(*stream.LastEventTimestamp)
			}
			inv.LastEvent[*stream.LogStreamName] = last
		}
		if resp.NextToken == nil {
			break
		}
		nextToken = resp.NextToken
	}
	return inv, nil
}

// VerifyResolvedApplications validates, from the forwarder status the OCM API
// reports (state, message, resolved_applications), that the service resolved
// applications for every configured log group. The audit-bearing "api" group
// must resolve all of its applications; every other configured group must
// resolve at least one of its documented applications (versions add and remove
// individual applications, so only presence per group is asserted there).
func VerifyResolvedApplications(fw *cmv1.LogForwarder) error {
	status := fw.Status()
	if status == nil || status.Empty() {
		return fmt.Errorf("log forwarder %s has no status reported yet", fw.ID())
	}
	resolved := status.ResolvedApplications()
	if len(resolved) == 0 {
		return fmt.Errorf("log forwarder %s resolved no applications (state %q, message %q)",
			fw.ID(), status.State(), status.Message())
	}

	groups := fw.Groups()
	if len(groups) == 0 {
		// Application-selected forwarder: the audit-bearing applications must
		// all be resolved (the caller already requires an audit-bearing
		// selection).
		return requireAllResolved(fw.ID(), "audit-bearing applications", AuditBearingApplications, resolved)
	}

	for _, group := range groups {
		if group == nil {
			continue
		}
		applications, known := LogGroupApplications[normalizeGroupID(group.ID())]
		if !known {
			// Unknown group (newer than this mapping): require any resolved
			// application rather than failing on the mapping's age.
			continue
		}
		if normalizeGroupID(group.ID()) == "api" {
			if err := requireAllResolved(fw.ID(), "\"api\" log group", applications, resolved); err != nil {
				return err
			}
			continue
		}
		if !anyResolved(applications, resolved) {
			return fmt.Errorf("log forwarder %s resolved no application of the %q log group "+
				"(expected one of %v; resolved: %v)", fw.ID(), group.ID(), applications, resolved)
		}
	}
	return nil
}

// requireAllResolved asserts every expected application appears in resolved.
func requireAllResolved(forwarderID, what string, expected, resolved []string) error {
	for _, app := range expected {
		if !slices.Contains(resolved, app) {
			return fmt.Errorf("log forwarder %s did not resolve %s: %q missing "+
				"(resolved: %v)", forwarderID, what, app, resolved)
		}
	}
	return nil
}

// anyResolved reports whether any expected application appears in resolved.
func anyResolved(expected, resolved []string) bool {
	for _, app := range expected {
		if slices.Contains(resolved, app) {
			return true
		}
	}
	return false
}

// failedLogForwarderStates are substrings of forwarder status states that indicate
// the service-side pipeline is not delivering. Exact state values are not part of
// a public contract, so matching is by these conservative failure markers.
var failedLogForwarderStates = []string{"error", "invalid", "failed", "degraded"}

// VerifyLogForwarderHealthy checks the service-side status of a forwarder. A
// forwarder without a status yet (recently created) passes: delivery itself is
// asserted by the destination-side specs.
func VerifyLogForwarderHealthy(fw *cmv1.LogForwarder) error {
	status := fw.Status()
	if status == nil || status.Empty() {
		return nil
	}
	state := strings.ToLower(status.State())
	for _, failed := range failedLogForwarderStates {
		if strings.Contains(state, failed) {
			return fmt.Errorf("log forwarder %s is not healthy: state %q, message %q",
				fw.ID(), status.State(), status.Message())
		}
	}
	return nil
}

// WaitForAuditMarkerInCloudWatch polls CloudWatch Logs until an event containing
// the marker arrives in the log group, and returns every matching event. notBefore
// scopes the query window (a couple of minutes of slack is added by the caller).
func WaitForAuditMarkerInCloudWatch(ctx context.Context, client *cloudwatchlogs.Client,
	logGroup, marker string, notBefore time.Time, timeout time.Duration,
) ([]cwtypes.FilteredLogEvent, error) {
	start := time.Now()
	deadline := start.Add(timeout)
	pattern := "\"" + marker + "\""
	startTime := notBefore.Add(-2 * time.Minute).UnixMilli()

	var lastErr error
	for {
		events, err := filterLogEvents(ctx, client, logGroup, pattern, startTime)
		if err != nil {
			lastErr = err
		} else if len(events) > 0 {
			return events, nil
		}

		if time.Now().After(deadline) {
			if lastErr != nil {
				return nil, fmt.Errorf("audit marker %q not found in CloudWatch log group %s within %s "+
					"(last query error: %v)", marker, logGroup, timeout, lastErr)
			}
			return nil, fmt.Errorf("audit marker %q not found in CloudWatch log group %s within %s: "+
				"control-plane log forwarding is not delivering", marker, logGroup, timeout)
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(30 * time.Second):
		}
	}
}

// filterLogEvents runs one FilterLogEvents query across all streams of a log
// group, following pagination, and returns the events matching the pattern.
func filterLogEvents(ctx context.Context, client *cloudwatchlogs.Client,
	logGroup, pattern string, startTimeMilli int64,
) ([]cwtypes.FilteredLogEvent, error) {
	var events []cwtypes.FilteredLogEvent
	var nextToken *string

	const maxPages = 10
	for range maxPages {
		input := &cloudwatchlogs.FilterLogEventsInput{
			LogGroupName:  &logGroup,
			FilterPattern: &pattern,
			StartTime:     &startTimeMilli,
			NextToken:     nextToken,
		}
		resp, err := client.FilterLogEvents(ctx, input)
		if err != nil {
			return nil, fmt.Errorf("filtering CloudWatch log events in %s: %w", logGroup, err)
		}
		events = append(events, resp.Events...)
		if resp.NextToken == nil {
			break
		}
		nextToken = resp.NextToken
	}
	return events, nil
}

// AuditEventForMarker parses CloudWatch events and returns the first Kubernetes
// audit record that references the marker namespace. Events may carry the audit
// record directly or wrapped as {"application": ..., "message": "<audit json>"};
// both shapes are unwrapped. A record matches when the marker is its object
// (objectRef.name, e.g. the namespace create/delete) OR its namespace
// (objectRef.namespace, e.g. controllers creating objects inside the marker
// namespace — observed to arrive before the namespace's own create record). A
// non-empty error means the marker events that arrived are not parseable audit
// records — i.e. forwarding delivers, but not audit content.
func AuditEventForMarker(events []cwtypes.FilteredLogEvent, marker string) (map[string]any, error) {
	var rawCandidates []string
	for _, event := range events {
		if event.Message == nil {
			continue
		}
		if doc, ok := parseAuditDocument(*event.Message); ok {
			if objectRefName(doc) == marker || objectRefNamespace(doc) == marker {
				return doc, nil
			}
		}
		rawCandidates = append(rawCandidates, *event.Message)
	}
	if len(rawCandidates) == 0 {
		return nil, fmt.Errorf("no CloudWatch event contains marker %q", marker)
	}
	sample := rawCandidates[0]
	if len(sample) > 300 {
		sample = sample[:300] + "..."
	}
	return nil, fmt.Errorf("marker %q found in %d CloudWatch event(s) but none parse as a Kubernetes audit "+
		"record referencing that namespace; first event: %s", marker, len(rawCandidates), sample)
}

// parseAuditDocument parses a message as an audit record, unwrapping the
// {"application": ..., "message": ...} envelope the forwarder may add.
func parseAuditDocument(message string) (map[string]any, bool) {
	doc, ok := parseJSONObject(message)
	if !ok {
		return nil, false
	}
	// Unwrap one envelope level: {"application": "kube-apiserver", "message": "{...}"}
	if _, hasVerb := doc["verb"]; !hasVerb {
		if inner, isString := doc["message"].(string); isString {
			if nested, nestedOK := parseJSONObject(inner); nestedOK {
				if _, nestedHasVerb := nested["verb"]; nestedHasVerb {
					return nested, true
				}
			}
		}
	}
	if _, hasVerb := doc["verb"]; !hasVerb {
		return nil, false
	}
	if _, hasObjectRef := doc["objectRef"]; !hasObjectRef {
		return nil, false
	}
	return doc, true
}

// parseJSONObject parses a JSON object without demanding any particular schema.
func parseJSONObject(s string) (map[string]any, bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") {
		return nil, false
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(s), &doc); err != nil {
		return nil, false
	}
	return doc, true
}

// objectRefName reads doc["objectRef"]["name"] from a parsed audit record.
func objectRefName(doc map[string]any) string {
	objectRef, ok := doc["objectRef"].(map[string]any)
	if !ok {
		return ""
	}
	name, _ := objectRef["name"].(string)
	return name
}

// objectRefNamespace reads doc["objectRef"]["namespace"] from a parsed audit record.
func objectRefNamespace(doc map[string]any) string {
	objectRef, ok := doc["objectRef"].(map[string]any)
	if !ok {
		return ""
	}
	namespace, _ := objectRef["namespace"].(string)
	return namespace
}

// DeleteCloudWatchLogForwarders deletes every control-plane log forwarder
// with a CloudWatch destination on the cluster (deleting the forwarder IS the
// disable: there is no disable flag, and deletion stops forwarding while the
// destination is kept). Returns the number of forwarders deleted.
func DeleteCloudWatchLogForwarders(ctx context.Context, conn *sdk.Connection, clusterID string) (int, error) {
	forwarders, err := ListLogForwarders(ctx, conn, clusterID)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, fw := range forwarders {
		if fw.Cloudwatch() == nil || fw.Cloudwatch().Empty() {
			continue
		}
		resp, err := conn.ClustersMgmt().V1().Clusters().Cluster(clusterID).
			ControlPlane().LogForwarders().LogForwarder(fw.ID()).Delete().SendContext(ctx)
		if err != nil {
			return deleted, fmt.Errorf("deleting log forwarder %s: %w", fw.ID(), err)
		}
		if resp.Status() >= 300 {
			return deleted, fmt.Errorf("deleting log forwarder %s: unexpected status %d", fw.ID(), resp.Status())
		}
		deleted++
	}
	return deleted, nil
}

// WaitForNoDelivery polls the CloudWatch destination for the duration of
// window and fails fast as soon as evidence of continued delivery appears:
// the marker's audit records (the marker is generated after the forwarder was
// deleted, so they can only exist if something is still forwarding) or any
// event timestamped after notBefore (plus a skew grace — events created
// before the deletion carry earlier timestamps even if ingested late, so this
// does not false-positive on in-flight records). Returns nil only when the
// whole window passes with no such evidence.
func WaitForNoDelivery(ctx context.Context, client *cloudwatchlogs.Client,
	logGroup, marker string, notBefore time.Time, window time.Duration,
) error {
	const skewGrace = 2 * time.Minute
	deadline := time.Now().Add(window)
	queryFrom := notBefore.Add(-skewGrace).UnixMilli()

	var lastNewest time.Time
	for {
		events, err := filterLogEvents(ctx, client, logGroup, "\""+marker+"\"", queryFrom)
		if err != nil {
			return fmt.Errorf("checking for the marker in CloudWatch log group %s: %w", logGroup, err)
		}
		if len(events) > 0 {
			return fmt.Errorf("marker %q arrived in CloudWatch log group %s although the log forwarder "+
				"was deleted: delivery did not stop", marker, logGroup)
		}

		// Any event timestamped after the deletion (plus skew grace) means the
		// pipeline is still delivering, marker or not.
		all, err := filterLogEvents(ctx, client, logGroup, "", queryFrom)
		if err != nil {
			return fmt.Errorf("checking for post-deletion events in CloudWatch log group %s: %w", logGroup, err)
		}
		for _, event := range all {
			if event.Timestamp == nil {
				continue
			}
			ts := time.UnixMilli(*event.Timestamp)
			if ts.After(lastNewest) {
				lastNewest = ts
			}
			if ts.After(notBefore.Add(skewGrace)) {
				return fmt.Errorf("event timestamped %s arrived in CloudWatch log group %s after the log "+
					"forwarder was deleted (%s): delivery did not stop", ts.Format(time.RFC3339), logGroup,
					notBefore.Format(time.RFC3339))
			}
		}

		if time.Now().After(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(30 * time.Second):
		}
	}
}

// SearchSplunkForMarker runs a one-shot Splunk search for the marker over the
// given index and returns the number of matching events. earliest bounds the
// search window from below. The token is never included in errors or results.
func SearchSplunkForMarker(ctx context.Context, endpoint, token, index, marker string, earliest time.Time) (int, error) {
	search := fmt.Sprintf("search index=%s \"%s\"", index, marker)
	form := url.Values{}
	form.Set("search", search)
	form.Set("exec_mode", "oneshot")
	form.Set("output_mode", "json")
	form.Set("earliest_time", earliest.Add(-2*time.Minute).UTC().Format(time.RFC3339))
	form.Set("latest_time", time.Now().Add(5*time.Minute).UTC().Format(time.RFC3339))
	form.Set("count", "100")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimSuffix(endpoint, "/")+"/services/search/jobs", strings.NewReader(form.Encode()))
	if err != nil {
		return 0, fmt.Errorf("building Splunk search request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := &http.Client{Timeout: 2 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("running Splunk search: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return 0, fmt.Errorf("reading Splunk search response (status %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("Splunk search failed with status %d", resp.StatusCode)
	}

	// output_mode=json returns either a bare JSON array of results or
	// {"results": [...]}; both decoders are accepted. The marker is unique, so
	// only the count matters.
	var results []map[string]any
	if err := json.Unmarshal(body, &results); err != nil {
		var wrapper struct {
			Results []map[string]any `json:"results"`
		}
		if err2 := json.Unmarshal(body, &wrapper); err2 != nil || wrapper.Results == nil {
			return 0, fmt.Errorf("parsing Splunk search response: unexpected format")
		}
		results = wrapper.Results
	}
	return len(results), nil
}
