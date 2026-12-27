// Package core contains cloud-agnostic types and interfaces for the FinOps dashboard.
package core

import (
	"sync/atomic"
	"time"
)

// Cloud represents a cloud provider.
type Cloud string

const (
	CloudAWS   Cloud = "aws"
	CloudAzure Cloud = "azure"
	CloudGCP   Cloud = "gcp"
)

// Account represents a cloud account/subscription/project.
type Account struct {
	ID       string            // AWS Account ID, Azure Subscription ID, GCP Project ID
	Name     string            // Display name (profile name, subscription name, etc.)
	Cloud    Cloud             // Which cloud provider
	Metadata map[string]string // Provider-specific metadata
}

// Budget represents a budget with spend tracking.
type Budget struct {
	Name     string   // Budget name
	Limit    float64  // Budget limit amount
	Actual   float64  // Actual spend
	Forecast *float64 // Forecasted spend (optional)
	Currency string   // Currency code (USD, EUR, etc.)
}

// ServiceCost represents cost for a single service.
type ServiceCost struct {
	ServiceName string  // Service name (e.g., "Amazon EC2", "Azure VMs")
	Cost        float64 // Cost amount
	Currency    string  // Currency code
}

// CostData contains cost information for an account.
type CostData struct {
	AccountID           string        // Account identifier
	CurrentPeriodCost   float64       // Cost in current period
	PreviousPeriodCost  float64       // Cost in previous period
	ServiceCosts        []ServiceCost // Breakdown by service
	Budgets             []Budget      // Associated budgets
	CurrentPeriodStart  time.Time     // Start of current period
	CurrentPeriodEnd    time.Time     // End of current period
	PreviousPeriodStart time.Time     // Start of previous period
	PreviousPeriodEnd   time.Time     // End of previous period
	PercentChange       *float64      // Percent change from previous period
	Currency            string        // Currency code
}

// TrendPoint represents a single data point in cost trend.
type TrendPoint struct {
	Period string  // Period identifier (e.g., "2024-01")
	Cost   float64 // Cost for that period
}

// ComputeInstance represents a VM/instance across clouds.
type ComputeInstance struct {
	ID     string            // Instance ID
	Name   string            // Instance name
	Type   string            // Instance type/size
	State  string            // running, stopped, terminated, etc.
	Region string            // Region/zone
	Tags   map[string]string // Tags/labels
}

// ComputeInstanceSummary provides aggregated instance counts.
type ComputeInstanceSummary struct {
	Running    int                       // Count of running instances
	Stopped    int                       // Count of stopped instances
	Terminated int                       // Count of terminated instances
	Other      int                       // Count of instances in other states
	ByRegion   map[string]map[string]int // region -> state -> count
}

// UntaggedResource represents a resource missing required tags.
type UntaggedResource struct {
	ID          string   // Resource ID
	Type        string   // Resource type (ec2, rds, lambda, etc.)
	Region      string   // Region
	Name        string   // Resource name
	MissingTags []string // List of missing required tags
}

// UnusedResource represents a resource that is not being utilized.
type UnusedResource struct {
	ID     string // Resource ID
	Type   string // Resource type (ebs-volume, eip, etc.)
	Region string // Region
	Reason string // Why it's considered unused

	Name        string            // Resource name
	Tags        map[string]string // Tags/labels
	SizeGB      int               // Provisioned size (volumes)
	MonthlyCost float64           `json:",omitempty"` // Estimated monthly cost, zero when unknown
}

// GP2Volume is a migration to review, distinct from removing an unused disk.
type GP2Volume struct {
	ID, Name, Region string
	Tags             map[string]string
	Reason           string
	MonthlySaving    *float64 // Positive USD delta at comparable performance, nil when unknown
}

// NATGatewayInfo represents a NAT Gateway with cost information.
type NATGatewayInfo struct {
	ID               string  // NAT Gateway ID
	Region           string  // Region
	State            string  // available, pending, etc.
	VPCID            string  // VPC ID
	SubnetID         string  // Subnet ID
	HourlyCost       float64 // Approximate hourly cost ($0.045/hr)
	BytesProcessed   int64   // Data processed (if available)
	IdleHours        int     // Hours with low/no traffic
	PotentialSavings float64 // Monthly savings if removed

	Tags map[string]string // Tags
}

// SnapshotInfo represents an EBS snapshot.
type SnapshotInfo struct {
	ID          string    // Snapshot ID
	Region      string    // Region
	VolumeID    string    // Source volume ID
	VolumeSize  int       // Size in GB
	CreatedTime time.Time // When created
	Age         int       // Age in days
	Description string    // Snapshot description
	Cost        float64   // Estimated monthly storage cost

	Tags map[string]string // Tags
}

// RDSInstanceInfo represents an RDS instance.
type RDSInstanceInfo struct {
	ID            string    // DB instance identifier
	Engine        string    // mysql, postgres, etc.
	InstanceClass string    // db.t3.micro, etc.
	Region        string    // Region
	Status        string    // available, stopped, etc.
	StoppedSince  time.Time // When stopped (if stopped)
	DaysStopped   int       // Days in stopped state
	HourlyCost    float64   // Approximate hourly cost when running
	StorageGB     int       // Allocated storage

	Tags        map[string]string // Tags
	MonthlyCost float64           // Estimated monthly storage cost, billed even while stopped
}

// ECSServiceInfo represents an ECS service.
type ECSServiceInfo struct {
	ClusterName    string  // ECS cluster name
	ServiceName    string  // Service name
	Region         string  // Region
	DesiredCount   int     // Desired task count
	RunningCount   int     // Running task count
	CPUUtilization float64 // Average CPU utilization %
	MemUtilization float64 // Average memory utilization %
	TaskDefinition string  // Task definition ARN
	LaunchType     string  // EC2 or FARGATE
	IsIdle         bool    // True if utilization < threshold
	Recommendation string  // Right-sizing recommendation
}

// Audit checks, as named in AuditError.Check.
const (
	CheckTags      = "tags"
	CheckVMs       = "stopped-vms"
	CheckVolumes   = "volumes"
	CheckGP2       = "gp2"
	CheckIPs       = "ips"
	CheckNAT       = "nat-gateways"
	CheckSnapshots = "snapshots"
	CheckDatabases = "databases"
	CheckECS       = "ecs"
	CheckBudgets   = "budgets"
)

// AuditError is a check that could not be completed. Its section of the report is incomplete:
// a missing finding does not mean the resource is gone.
type AuditError struct {
	Check   string
	Region  string // empty when the check is not regional
	Message string
}

// Failed reports whether check is incomplete in any region.
func (r *AuditReport) Failed(check string) bool {
	for _, e := range r.Errors {
		if e.Check == check {
			return true
		}
	}
	return false
}

// Confidence of a Finding.
const (
	Likely = "likely" // nothing uses it
	Review = "review" // may still be needed; the saving is a guess
)

// Finding is one entry of the savings backlog.
type Finding struct {
	Kind, Region, ResourceID string // Kind is an audit check
	Name, Owner, Detail      string
	MonthlySaving            *float64 // estimate in USD; nil = unknown
	Confidence               string
}

// AuditReport contains the results of a FinOps audit.
type AuditReport struct {
	AccountID         string             // Account identifier
	UntaggedResources []UntaggedResource // Resources missing required tags
	StoppedInstances  []ComputeInstance  // Stopped compute instances
	UnusedVolumes     []UnusedResource   // Unattached volumes
	GP2Volumes        []GP2Volume        // Attached gp2 to gp3 candidates
	UnusedIPs         []UnusedResource   // Unassociated IPs
	BudgetAlerts      []Budget           // Budgets that have been exceeded

	// Extended audits
	IdleNATGateways    []NATGatewayInfo  // NAT Gateways with low traffic
	OldSnapshots       []SnapshotInfo    // EBS snapshots older than threshold
	IdleRDSInstances   []RDSInstanceInfo // RDS instances stopped for too long
	OverProvisionedECS []ECSServiceInfo  // ECS services with low utilization

	Errors  []AuditError // Checks that could not be completed
	Regions []string     // Regions audited; empty = no regional limit
}

// AccountData combines all data for a single account.
type AccountData struct {
	Account        Account                 // Account info
	CostData       CostData                // Cost information
	ComputeSummary *ComputeInstanceSummary // Compute instance summary
	Trend          []TrendPoint            // 6-month cost trend
	Audit          *AuditReport            // Audit report (if requested)
	Success        bool                    // Whether data fetch was successful
	Error          error                   // Error if fetch failed
}

// TimeRange specifies the time period for cost queries.
type TimeRange struct {
	Days int // Number of days (0 = current month)
}

// CostFilter contains filters for cost queries.
type CostFilter struct {
	Tags      map[string]string // Tag filters (key=value)
	TimeRange TimeRange         // Time range
}

// AuditOptions specifies what to check in an audit.
type AuditOptions struct {
	Regions       []string // Regions to audit
	CheckUntagged bool     // Check for untagged resources
	CheckStopped  bool     // Check for stopped instances
	CheckUnused   bool     // Check for unused resources
}

// ExportFormat represents output format options.
type ExportFormat string

const (
	ExportCSV  ExportFormat = "csv"
	ExportJSON ExportFormat = "json"
	ExportPDF  ExportFormat = "pdf"
)

// ExportConfig specifies export destination settings.
type ExportConfig struct {
	Formats      []ExportFormat // Output formats
	LocalDir     string         // Local directory for output
	S3Bucket     string         // S3 bucket (optional)
	S3Prefix     string         // S3 key prefix (optional)
	S3Profile    string         // AWS profile for S3 (optional)
	SlackChannel string         // Slack channel (optional)
	SlackToken   string         // Slack token (optional)
}

// CostRow is one daily cost line collected into the store.
type CostRow struct {
	Day       time.Time
	Service   string
	Region    string
	UsageType string
	Tags      map[string]string
	Cost      float64
	Currency  string
}

// Anomaly is a detected cost anomaly.
type Anomaly struct {
	ID       string
	Service  string
	StartDay time.Time
	EndDay   time.Time
	Impact   float64
	Source   string
}

// CostTagKeys lists tag/label keys collected as extra cost breakdowns. Set from config at startup.
var CostTagKeys = []string{"Environment", "Team", "Owner", "CostCenter"}

// Cost metric names (config key cost_metric).
const (
	MetricAmortized = "amortized" // reservations/savings plans spread over their term (AWS AmortizedCost, Azure AmortizedCost)
	MetricActual    = "actual"    // as billed (AWS UnblendedCost, Azure ActualCost)
)

// CostMetric selects the cost definition collected from AWS and Azure. GCP always reports
// cost net of credits, which is its closest equivalent of either. Set from config at startup.
var CostMetric = MetricAmortized

// ValidMetric reports whether m is a supported cost metric.
func ValidMetric(m string) bool { return m == MetricAmortized || m == MetricActual }

// BilledAPIRequests counts provider API requests that are billed per call (AWS Cost Explorer).
// Providers add to it; the collector reads the delta around each connection sync.
var BilledAPIRequests atomic.Int64
