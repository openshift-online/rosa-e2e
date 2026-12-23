package verifiers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	sdk "github.com/openshift-online/ocm-sdk-go"

	"github.com/openshift-online/rosa-e2e/pkg/reporting"
)

// Day-2 AWS tag validation (ROSAENG-77761): the specs verify that OCM tag
// edits reach the cluster's running EC2 workers without replacing them —
// the coverage the CLI suite dropped when it split CLI/OCM assertions from
// AWS-side reconciliation (openshift/rosa#3770, ROSAENG-77552).
//
// OCM never returns raw EC2 state, and the audit trail of whether a tag
// propagated is only observable in AWS, so these helpers read both sides:
// the OCM tag API (merge semantics: a string value sets/updates a key, a
// JSON null deletes it) and EC2 instance tags attributed to a node pool
// through the api.openshift.com/nodepool-ocm and api.openshift.com/id
// system tags.

const (
	clustersMgmtPath = "/api/clusters_mgmt/v1/clusters/"

	// clusterAWSField and nodePoolAWSField name the JSON fields carrying
	// the tag maps on the cluster and node pool resources respectively.
	clusterAWSField   = "aws"
	nodePoolAWSField  = "aws_node_pool"
	nodePoolOCMTagKey = "api.openshift.com/nodepool-ocm"
	clusterIDTagKey   = "api.openshift.com/id"
)

// tagPatchTarget names one of the two tag PATCH routes. Both fields are
// built from the literals below and are never derived from a request, and
// the routes carry a "-" where the cluster and node pool identifiers belong,
// so a failure can say which PATCH broke, and against which route, without
// naming a customer resource.
type tagPatchTarget struct {
	label    string
	endpoint string
}

const (
	clusterTagLabel    = "cluster"
	clusterTagEndpoint = clustersMgmtPath + "-"

	nodePoolTagLabel    = "node pool"
	nodePoolTagEndpoint = clustersMgmtPath + "-/node_pools/-"
)

var (
	clusterTagTarget  = tagPatchTarget{label: clusterTagLabel, endpoint: clusterTagEndpoint}
	nodePoolTagTarget = tagPatchTarget{label: nodePoolTagLabel, endpoint: nodePoolTagEndpoint}
)

// GetClusterUserTags returns the customer-managed cluster AWS tags
// (protected/system keys omitted).
func GetClusterUserTags(ctx context.Context, conn *sdk.Connection, clusterID string) (map[string]string, error) {
	return getUserTags(ctx, conn, clustersMgmtPath+url.PathEscape(clusterID), clusterAWSField)
}

// GetNodePoolUserTags returns a node pool's customer tags. The API reports
// the effective set: the pool's own tags merged underneath the cluster
// tags, with the pool value winning on a conflicting key.
func GetNodePoolUserTags(ctx context.Context, conn *sdk.Connection, clusterID, poolID string) (map[string]string, error) {
	path := clustersMgmtPath + url.PathEscape(clusterID) + "/node_pools/" + url.PathEscape(poolID)
	return getUserTags(ctx, conn, path, nodePoolAWSField)
}

func getUserTags(ctx context.Context, conn *sdk.Connection, path, field string) (map[string]string, error) {
	response, err := conn.Get().Path(path).Parameter("fetchUserTagsOnly", true).SendContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading AWS tags: %w", err)
	}
	if response.Status() >= 400 {
		return nil, fmt.Errorf("reading AWS tags: HTTP %d", response.Status())
	}
	return parseUserTags(response.Bytes(), field)
}

// parseUserTags decodes a tag-map response body, dropping null markers
// (deleted keys) from the result. Split from getUserTags for unit testing.
func parseUserTags(body []byte, field string) (map[string]string, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(body, &object); err != nil {
		return nil, fmt.Errorf("decoding AWS tags response: %w", err)
	}
	var awsFields struct {
		Tags map[string]*string `json:"tags"`
	}
	if len(object[field]) > 0 {
		if err := json.Unmarshal(object[field], &awsFields); err != nil {
			return nil, fmt.Errorf("decoding AWS tags: %w", err)
		}
	}
	tags := make(map[string]string, len(awsFields.Tags))
	for key, value := range awsFields.Tags {
		if value != nil {
			tags[key] = *value
		}
	}
	return tags, nil
}

// UpdateClusterTags applies nullable tag changes to the cluster's aws.tags:
// a string value sets or updates the key, a nil value deletes it. Keys not
// mentioned are left untouched (merge semantics).
func UpdateClusterTags(ctx context.Context, conn *sdk.Connection, clusterID string, changes map[string]*string) error {
	path := clustersMgmtPath + url.PathEscape(clusterID)
	return patchTags(ctx, conn, path, clusterAWSField, clusterTagTarget, changes)
}

// UpdateNodePoolTags applies nullable tag changes to a node pool's
// aws_node_pool.tags with the same merge semantics.
func UpdateNodePoolTags(ctx context.Context, conn *sdk.Connection, clusterID, poolID string, changes map[string]*string) error {
	path := clustersMgmtPath + url.PathEscape(clusterID) + "/node_pools/" + url.PathEscape(poolID)
	return patchTags(ctx, conn, path, nodePoolAWSField, nodePoolTagTarget, changes)
}

func patchTags(ctx context.Context, conn *sdk.Connection, path, field string, target tagPatchTarget,
	changes map[string]*string) error {
	body, err := tagsPatchBody(field, changes)
	if err != nil {
		return err
	}
	response, err := conn.Patch().
		Path(path).
		Header("Content-Type", "application/json").
		Bytes(body).
		SendContext(ctx)

	// Request.SendContext returns a nil response whenever Connection.RoundTrip
	// fails, which covers the transport error and the non-JSON content type: the
	// status is lost in both cases. It returns a non-nil response together with
	// an error when the status line arrived but the body could not be read, and
	// then the status is the one signal still worth reporting.
	var status int
	var responseBody []byte
	if response != nil {
		status, responseBody = response.Status(), response.Bytes()
	}
	return tagPatchOutcome(target, status, responseBody, err)
}

// tagPatchOutcome maps the result of a tag PATCH to nil or to an error safe
// to publish in CI output. The failure conditions are exactly the ones
// patchTags has always applied: a send error, or a status of 400 or above.
// It is split from patchTags so the diagnostics are unit-testable without a
// live service.
//
// Everything beyond the fixed target strings comes from pkg/reporting, which
// is where this repository decides what an OCM failure may disclose. A tag
// failure publishes the HTTP status, the "code" of an OCM error document when
// it parses and matches the allowlist, and a fixed class for a send failure —
// nothing else. The reason, details, href, headers and the response body are
// dropped, and the send error's own text is never rendered: it embeds the
// request URL, hence the cluster and node pool IDs, and for a non-JSON
// response it also embeds a summary of the body.
//
// The operation ID is dropped rather than filtered out of a rendered string.
// The published clusters_mgmt v1 error schema does not define the field, and
// the SDK describes its value as one the serving deployment chooses, so no
// contract bounds what it may contain. DescribeOCMResponseCodeOnly's shared
// parser still extracts it, but that formatter discards it and has no field
// for it, so no shape allowlist has to hold for this output to stay safe.
//
// The returned error deliberately does not wrap the send error: Gomega prints
// a failing error's unexported fields by reflection, so a retained *url.Error
// would reach the CI log in full despite never appearing in Error().
func tagPatchOutcome(target tagPatchTarget, status int, body []byte, sendErr error) error {
	switch {
	case sendErr == nil && status < 400:
		return nil
	case status == 0:
		return fmt.Errorf("updating %s AWS tags: %s",
			target.label, reporting.DescribeOCMTransportError(target.endpoint, sendErr))
	case sendErr != nil:
		// A status arrived but its body did not, so the code is normally
		// unavailable and the status carries the diagnosis. Name the read
		// failure first: the status alone may well be a 2xx.
		return fmt.Errorf("updating %s AWS tags: response body could not be read; %s",
			target.label, reporting.DescribeOCMResponseCodeOnly(target.endpoint, status, body))
	default:
		return fmt.Errorf("updating %s AWS tags: %s",
			target.label, reporting.DescribeOCMResponseCodeOnly(target.endpoint, status, body))
	}
}

// tagsPatchBody builds the minimal merge-patch body for a tag update. Split
// from patchTags for unit testing.
func tagsPatchBody(field string, changes map[string]*string) ([]byte, error) {
	tagsJSON, err := json.Marshal(changes)
	if err != nil {
		return nil, fmt.Errorf("encoding AWS tag changes: %w", err)
	}
	return json.Marshal(map[string]json.RawMessage{
		field: json.RawMessage(`{"tags":` + string(tagsJSON) + `}`),
	})
}

// GetPoolInstances returns the EC2 instances attributed to a node pool.
// EC2 keeps returning terminated instances after replacement, so callers
// must filter by state (see RunningInstanceIDs) before reasoning about
// worker identity.
func GetPoolInstances(ctx context.Context, client *ec2.Client, clusterID, poolID string) ([]types.Instance, error) {
	var instances []types.Instance
	input := &ec2.DescribeInstancesInput{
		Filters: []types.Filter{
			{Name: stringPtr("tag:" + nodePoolOCMTagKey), Values: []string{poolID}},
			{Name: stringPtr("tag:" + clusterIDTagKey), Values: []string{clusterID}},
		},
	}
	paginator := ec2.NewDescribeInstancesPaginator(client, input)
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("describing instances for pool %s: %w", poolID, err)
		}
		for _, reservation := range page.Reservations {
			instances = append(instances, reservation.Instances...)
		}
	}
	return instances, nil
}

// RunningInstanceIDs returns the sorted instance IDs of the running
// instances — the stable identity set a tag edit must not change.
func RunningInstanceIDs(instances []types.Instance) []string {
	ids := make([]string, 0, len(instances))
	for _, instance := range instances {
		if instance.State != nil && instance.State.Name == types.InstanceStateNameRunning {
			ids = append(ids, aws.ToString(instance.InstanceId))
		}
	}
	sort.Strings(ids)
	return ids
}

// InstanceTagValue returns the value of an instance tag, and whether it is
// present. An empty value is present-but-empty, which is distinct from
// absent.
func InstanceTagValue(instance types.Instance, key string) (string, bool) {
	for _, tag := range instance.Tags {
		if aws.ToString(tag.Key) == key {
			return aws.ToString(tag.Value), true
		}
	}
	return "", false
}

// SupportsUserTagEdits reports whether a control-plane version supports
// post-creation (day-2) user-tag edits (4.20.0-0.a or newer; the service
// rejects older versions — day-1 user tags are not version-gated).
// Version strings like "4.19.0-rc.4" or "5.0.4" parse tolerantly: only the
// major and minor segments matter and each takes its leading digits.
func SupportsUserTagEdits(rawVersion string) bool {
	parts := strings.SplitN(rawVersion, ".", 3)
	if len(parts) < 2 {
		return false
	}
	major, err := strconv.Atoi(leadingDigits(parts[0]))
	if err != nil {
		return false
	}
	minor, err := strconv.Atoi(leadingDigits(parts[1]))
	if err != nil {
		return false
	}
	if major > 4 {
		return true
	}
	return major == 4 && minor >= 20
}

func leadingDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}
