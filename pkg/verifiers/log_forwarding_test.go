package verifiers

import (
	"testing"

	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	cmv1 "github.com/openshift-online/ocm-sdk-go/clustersmgmt/v1"
)

func TestAuditEventForMarker(t *testing.T) {
	const marker = "e2e-audfwd-ab12cd"

	auditRecord := `{"kind":"Event","apiVersion":"audit.k8s.io/v1","verb":"create",` +
		`"stage":"ResponseComplete","objectRef":{"apiVersion":"v1","kind":"Namespace",` +
		`"name":"` + marker + `"},"user":{"username":"admin"}}`
	wrappedRecord := `{"application":"kube-apiserver","message":` +
		`"{\"verb\":\"delete\",\"objectRef\":{\"name\":\"` + marker + `\"}}"}`
	unrelatedRecord := `{"verb":"create","objectRef":{"name":"some-other-namespace"}}`
	plainLine := "kube-apiserver I0102 something happened"

	t.Run("direct audit record", func(t *testing.T) {
		events := []cwtypes.FilteredLogEvent{{Message: strPtr(unrelatedRecord)}, {Message: strPtr(auditRecord)}}
		doc, err := AuditEventForMarker(events, marker)
		if err != nil {
			t.Fatalf("expected audit record, got error: %v", err)
		}
		if doc["verb"] != "create" {
			t.Errorf("expected verb create, got %v", doc["verb"])
		}
	})

	t.Run("envelope-wrapped audit record", func(t *testing.T) {
		events := []cwtypes.FilteredLogEvent{{Message: strPtr(wrappedRecord)}}
		doc, err := AuditEventForMarker(events, marker)
		if err != nil {
			t.Fatalf("expected unwrapped audit record, got error: %v", err)
		}
		if doc["verb"] != "delete" {
			t.Errorf("expected verb delete, got %v", doc["verb"])
		}
	})

	t.Run("record for an object inside the marker namespace", func(t *testing.T) {
		// Observed on a live cluster: controllers creating objects inside the
		// marker namespace arrive before the namespace's own create record;
		// their objectRef.name is the object, not the namespace.
		scopedRecord := `{"kind":"Event","apiVersion":"audit.k8s.io/v1","verb":"create",` +
			`"stage":"ResponseComplete","objectRef":{"kind":"ServiceAccount","namespace":"` + marker + `",` +
			`"name":"default"},"user":{"username":"system:serviceaccount:kube-system:service-account-controller"}}`
		events := []cwtypes.FilteredLogEvent{{Message: strPtr(scopedRecord)}}
		doc, err := AuditEventForMarker(events, marker)
		if err != nil {
			t.Fatalf("expected namespace-scoped audit record to match, got error: %v", err)
		}
		if doc["verb"] != "create" {
			t.Errorf("expected verb create, got %v", doc["verb"])
		}
	})

	t.Run("marker present but not an audit record", func(t *testing.T) {
		events := []cwtypes.FilteredLogEvent{{Message: strPtr(plainLine + " " + marker)}}
		_, err := AuditEventForMarker(events, marker)
		if err == nil {
			t.Fatal("expected an error for a non-audit event carrying the marker")
		}
	})

	t.Run("audit record for a different object", func(t *testing.T) {
		events := []cwtypes.FilteredLogEvent{{Message: strPtr(unrelatedRecord)}}
		_, err := AuditEventForMarker(events, marker)
		if err == nil {
			t.Fatal("expected an error when no record matches the marker object")
		}
	})

	t.Run("no events at all", func(t *testing.T) {
		_, err := AuditEventForMarker(nil, marker)
		if err == nil {
			t.Fatal("expected an error with no events")
		}
	})
}

func TestFindCloudWatchLogForwarder(t *testing.T) {
	newForwarder := func(t *testing.T, logGroup string, groups []string, applications []string) *cmv1.LogForwarder {
		t.Helper()
		builder := cmv1.NewLogForwarder()
		if logGroup != "" {
			builder = builder.Cloudwatch(cmv1.NewLogForwarderCloudWatchConfig().
				LogGroupName(logGroup).
				LogDistributionRoleArn("arn:aws:iam::123456789012:role/CustomerLogDistribution-test"))
		}
		for _, group := range groups {
			builder = builder.Groups(cmv1.NewLogForwarderGroup().ID(group))
		}
		builder = builder.Applications(applications...)
		fw, err := builder.Build()
		if err != nil {
			t.Fatalf("building forwarder: %v", err)
		}
		return fw
	}

	t.Run("api group forwarder", func(t *testing.T) {
		fw, err := FindCloudWatchLogForwarder(
			[]*cmv1.LogForwarder{newForwarder(t, "rosa-e2e-logs", []string{"api"}, nil)}, "rosa-e2e-logs")
		if err != nil {
			t.Fatalf("expected forwarder, got error: %v", err)
		}
		if fw.Cloudwatch().LogGroupName() != "rosa-e2e-logs" {
			t.Errorf("unexpected log group %s", fw.Cloudwatch().LogGroupName())
		}
	})

	t.Run("audit-bearing application forwarder", func(t *testing.T) {
		_, err := FindCloudWatchLogForwarder(
			[]*cmv1.LogForwarder{newForwarder(t, "rosa-e2e-logs", nil, []string{"kube-apiserver"})}, "")
		if err != nil {
			t.Fatalf("application-selected forwarder should pass: %v", err)
		}
	})

	t.Run("non-audit forwarder ahead of a valid one", func(t *testing.T) {
		fw, err := FindCloudWatchLogForwarder([]*cmv1.LogForwarder{
			newForwarder(t, "other-logs", []string{"scheduler"}, nil),
			newForwarder(t, "rosa-e2e-logs", []string{"api"}, nil),
		}, "rosa-e2e-logs")
		if err != nil {
			t.Fatalf("a scheduler-only forwarder ahead of a valid one must not fail the search: %v", err)
		}
		if fw.Cloudwatch().LogGroupName() != "rosa-e2e-logs" {
			t.Errorf("expected the api forwarder, got log group %s", fw.Cloudwatch().LogGroupName())
		}
	})

	t.Run("wrong-group forwarder ahead of a matching one", func(t *testing.T) {
		fw, err := FindCloudWatchLogForwarder([]*cmv1.LogForwarder{
			newForwarder(t, "other-group", []string{"api"}, nil),
			newForwarder(t, "rosa-e2e-logs", []string{"api"}, nil),
		}, "rosa-e2e-logs")
		if err != nil {
			t.Fatalf("a mismatched-group forwarder ahead of a matching one must not fail the search: %v", err)
		}
		if fw.Cloudwatch().LogGroupName() != "rosa-e2e-logs" {
			t.Errorf("expected the matching forwarder, got log group %s", fw.Cloudwatch().LogGroupName())
		}
	})

	t.Run("wrong log group", func(t *testing.T) {
		_, err := FindCloudWatchLogForwarder(
			[]*cmv1.LogForwarder{newForwarder(t, "other-group", []string{"api"}, nil)}, "rosa-e2e-logs")
		if err == nil {
			t.Fatal("expected mismatched log group to fail")
		}
	})

	t.Run("no audit-bearing selection", func(t *testing.T) {
		_, err := FindCloudWatchLogForwarder(
			[]*cmv1.LogForwarder{newForwarder(t, "rosa-e2e-logs", []string{"scheduler"}, nil)}, "")
		if err == nil {
			t.Fatal("expected non-audit group selection to fail")
		}
	})

	t.Run("no cloudwatch destination", func(t *testing.T) {
		_, err := FindCloudWatchLogForwarder(
			[]*cmv1.LogForwarder{newForwarder(t, "", []string{"api"}, nil)}, "")
		if err == nil {
			t.Fatal("expected missing CloudWatch destination to fail")
		}
	})
}

func TestVerifyLogForwarderHealthy(t *testing.T) {
	statusForwarder := func(t *testing.T, state string) *cmv1.LogForwarder {
		t.Helper()
		fw, err := cmv1.NewLogForwarder().
			Cloudwatch(cmv1.NewLogForwarderCloudWatchConfig().LogGroupName("g")).
			Status(cmv1.NewLogForwarderStatus().State(state).Message("msg")).
			Build()
		if err != nil {
			t.Fatalf("building forwarder: %v", err)
		}
		return fw
	}

	for _, state := range []string{"ready", "active", ""} {
		if err := VerifyLogForwarderHealthy(statusForwarder(t, state)); err != nil {
			t.Errorf("state %q should be healthy, got: %v", state, err)
		}
	}
	for _, state := range []string{"error", "InvalidConfiguration", "failed", "Degraded"} {
		if err := VerifyLogForwarderHealthy(statusForwarder(t, state)); err == nil {
			t.Errorf("state %q should be unhealthy", state)
		}
	}

	// No status at all (recently created forwarder) passes.
	noStatus, err := cmv1.NewLogForwarder().
		Cloudwatch(cmv1.NewLogForwarderCloudWatchConfig().LogGroupName("g")).Build()
	if err != nil {
		t.Fatalf("building forwarder: %v", err)
	}
	if err := VerifyLogForwarderHealthy(noStatus); err != nil {
		t.Errorf("forwarder without status should pass, got: %v", err)
	}
}

func strPtr(s string) *string { return &s }
