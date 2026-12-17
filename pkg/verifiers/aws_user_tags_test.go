package verifiers

import (
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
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
	if awsFields.Tags["update"] == nil || *awsFields.Tags["update"] != "new" {
		t.Error(`expected update="new"`)
	}
	// Two-value lookup: a missing key also reads as nil, so require the
	// key to exist AND hold an explicit null.
	deleted, ok := awsFields.Tags["delete"]
	if !ok || deleted != nil {
		t.Error("expected delete key present with null value")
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
