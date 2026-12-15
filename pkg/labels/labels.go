package labels

import (
	"github.com/onsi/ginkgo/v2"
)

// Importance of test cases
var (
	Low      = ginkgo.Label("Importance:Low")
	Medium   = ginkgo.Label("Importance:Medium")
	High     = ginkgo.Label("Importance:High")
	Critical = ginkgo.Label("Importance:Critical")
)

// Positivity of test cases
var (
	Positive = ginkgo.Label("Positivity:Positive")
	Negative = ginkgo.Label("Positivity:Negative")
)

// Speed of test cases
var (
	Slow = ginkgo.Label("Speed:Slow")
)

// Platform labels (filter by product)
var (
	HCP     = ginkgo.Label("Platform:HCP")
	Classic = ginkgo.Label("Platform:Classic")
	OSDAWS  = ginkgo.Label("Platform:OSD-AWS")
	OSDGCP  = ginkgo.Label("Platform:OSD-GCP")
)

// Infrastructure access labels
var (
	MCAccess        = ginkgo.Label("Access:MC")
	SCAccess        = ginkgo.Label("Access:SC")
	PublicAPIAccess = ginkgo.Label("Access:PublicAPI")
	BackplaneAccess = ginkgo.Label("Access:BackPlane")
)

// Lifecycle labels
var (
	Informing = ginkgo.Label("Lifecycle:informing")
)

// Feature labels (cluster-level features; use to include/exclude feature-specific test suites)
var (
	FIPS          = ginkgo.Label("Feature:FIPS")
	KMS           = ginkgo.Label("Feature:KMS")
	Autoscaling   = ginkgo.Label("Feature:Autoscaling")
	SharedVPC     = ginkgo.Label("Feature:SharedVPC")
	ZeroEgress    = ginkgo.Label("Feature:ZeroEgress")
	LogForwarding = ginkgo.Label("Feature:LogForwarding")
	PrivateLink   = ginkgo.Label("Feature:PrivateLink")
	Proxy         = ginkgo.Label("Feature:Proxy")
)

// Test area categories
var (
	ClusterLifecycle = ginkgo.Label("Area:ClusterLifecycle")
	DataPlane        = ginkgo.Label("Area:DataPlane")
	ManagedService   = ginkgo.Label("Area:ManagedService")
	CustomerFeatures = ginkgo.Label("Area:CustomerFeatures")
	Infrastructure   = ginkgo.Label("Area:Infrastructure")
	ManagementPlane  = ginkgo.Label("Area:ManagementPlane")
	Monitoring       = ginkgo.Label("Area:Monitoring")
	Upgrade          = ginkgo.Label("Area:Upgrade")
)
