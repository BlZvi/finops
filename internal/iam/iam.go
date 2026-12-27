// Package iam holds the least-privilege permission sets for reader and writer identities.
// Terraform/CloudFormation templates under iam/ mirror these lists; the coverage test keeps
// code and lists in sync.
package iam

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// AWS actions.
var awsReader = []string{
	"ce:GetCostAndUsage", "ce:GetCostForecast", "ce:GetDimensionValues", "ce:GetTags",
	"ce:GetAnomalies", "ce:GetAnomalyMonitors", "ce:GetAnomalySubscriptions",
	"budgets:ViewBudget", "sts:GetCallerIdentity",
	"ec2:DescribeInstances", "ec2:DescribeRegions", "ec2:DescribeVolumes", "ec2:DescribeAddresses",
	"ec2:DescribeNatGateways", "ec2:DescribeSnapshots", "ec2:DescribeAvailabilityZones",
	"rds:DescribeDBInstances", "rds:ListTagsForResource",
	"lambda:ListFunctions", "lambda:ListTags",
	"elasticloadbalancing:DescribeLoadBalancers", "elasticloadbalancing:DescribeTags",
	"ecs:ListClusters", "ecs:ListServices", "ecs:DescribeServices",
}

var awsReaderOrg = []string{"organizations:ListAccounts", "organizations:DescribeOrganization"}

// Writer actions are scoped by resource name or tag condition in the templates.
var awsWriter = []string{
	"budgets:ViewBudget", "budgets:ModifyBudget",
	"ce:CreateAnomalyMonitor", "ce:CreateAnomalySubscription",
	"ce:UpdateAnomalyMonitor", "ce:UpdateAnomalySubscription",
	"ce:DeleteAnomalyMonitor", "ce:DeleteAnomalySubscription",
	"ce:GetAnomalyMonitors", "ce:GetAnomalySubscriptions", "ce:TagResource",
	"s3:PutObject", "sts:GetCallerIdentity",
}

var azureReader = []string{
	"Microsoft.CostManagement/query/action", "Microsoft.CostManagement/query/read",
	"Microsoft.CostManagement/forecast/read", "Microsoft.CostManagement/dimensions/read",
	"Microsoft.CostManagement/alerts/read", "Microsoft.Consumption/budgets/read",
	"Microsoft.Resources/subscriptions/read", "Microsoft.Resources/subscriptions/resourceGroups/read",
	"Microsoft.Management/managementGroups/read", "Microsoft.Management/managementGroups/descendants/read",
	"Microsoft.Compute/virtualMachines/read", "Microsoft.Compute/virtualMachines/instanceView/read",
	"Microsoft.Compute/disks/read", "Microsoft.Network/publicIPAddresses/read",
}

var azureWriter = []string{
	"Microsoft.Consumption/budgets/read", "Microsoft.Consumption/budgets/write", "Microsoft.Consumption/budgets/delete",
	"Microsoft.CostManagement/scheduledActions/read", "Microsoft.CostManagement/scheduledActions/write",
	"Microsoft.CostManagement/scheduledActions/delete", "Microsoft.CostManagement/views/read",
	"Microsoft.Resources/subscriptions/read",
}

var gcpReader = []string{
	"billing.accounts.get", "billing.accounts.getSpendingInformation", "billing.budgets.get", "billing.budgets.list",
	"billing.resourcebudgets.read", "resourcemanager.projects.get", "resourcemanager.projects.list",
	"compute.instances.list", "compute.zones.list", "compute.disks.list", "compute.addresses.list",
}

var gcpWriter = []string{
	"billing.budgets.create", "billing.budgets.update", "billing.budgets.delete", "billing.budgets.get", "billing.budgets.list",
	"billing.resourcebudgets.read", "billing.resourcebudgets.write", "billing.accounts.get",
	"resourcemanager.projects.get",
}

// GCP predefined roles granted alongside the custom role (resource-scoped in the templates).
var gcpReaderRoles = []string{"roles/bigquery.dataViewer", "roles/bigquery.jobUser"}
var gcpWriterRoles = []string{"roles/storage.objectCreator"}

// Azure data-plane role for report upload (container scoped).
var azureWriterRoles = []string{"Storage Blob Data Contributor"}

// Actions returns the actions for cloud+mode. includeOrg adds the AWS management-account set.
func Actions(cloud, mode string, includeOrg bool) ([]string, error) {
	var out []string
	switch cloud + "/" + mode {
	case "aws/read":
		out = append(out, awsReader...)
		if includeOrg {
			out = append(out, awsReaderOrg...)
		}
	case "aws/write":
		out = append(out, awsWriter...)
	case "azure/read":
		out = append(out, azureReader...)
	case "azure/write":
		out = append(out, azureWriter...)
	case "gcp/read":
		out = append(out, gcpReader...)
	case "gcp/write":
		out = append(out, gcpWriter...)
	default:
		return nil, fmt.Errorf("unsupported cloud/mode %s/%s (cloud aws|azure|gcp, mode read|write)", cloud, mode)
	}
	sort.Strings(out)
	return out, nil
}

// Roles returns predefined roles that accompany the custom role.
func Roles(cloud, mode string) []string {
	switch cloud + "/" + mode {
	case "gcp/read":
		return gcpReaderRoles
	case "gcp/write":
		return gcpWriterRoles
	case "azure/write":
		return azureWriterRoles
	}
	return nil
}

// Render prints the policy as json or terraform.
func Render(cloud, mode, format string, includeOrg bool) (string, error) {
	acts, err := Actions(cloud, mode, includeOrg)
	if err != nil {
		return "", err
	}
	name := "finops-" + mode
	switch format {
	case "", "json":
		return renderJSON(cloud, mode, acts)
	case "terraform":
		return renderTerraform(cloud, name, mode, acts), nil
	}
	return "", fmt.Errorf("unsupported format %q (json|terraform)", format)
}

func renderJSON(cloud, mode string, acts []string) (string, error) {
	var doc any
	switch cloud {
	case "aws":
		stmt := map[string]any{"Effect": "Allow", "Action": acts, "Resource": "*"}
		if mode == "write" {
			// Resource scoping and tag conditions are applied in the Terraform/CloudFormation templates.
			stmt["Resource"] = "*"
			stmt["Sid"] = "FinOpsWriterUnscoped_UseTemplatesForScoping"
		}
		doc = map[string]any{"Version": "2012-10-17", "Statement": []any{stmt}}
	case "azure":
		doc = map[string]any{"Name": "FinOps " + strings.ToUpper(mode[:1]) + mode[1:], "IsCustom": true,
			"Description": "finops-dashboard " + mode + " role", "Actions": acts, "NotActions": []string{}, "DataActions": []string{},
			"AssignableScopes": []string{"/subscriptions/<subscription-id>"}}
	case "gcp":
		doc = map[string]any{"title": "finops " + mode, "description": "finops-dashboard " + mode + " role",
			"stage": "GA", "includedPermissions": acts, "predefinedRolesOnResources": Roles(cloud, mode)}
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	return string(b) + "\n", err
}

func quoteList(l []string) string {
	q := make([]string, len(l))
	for i, s := range l {
		q[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(q, ", ")
}

func renderTerraform(cloud, name, mode string, acts []string) string {
	switch cloud {
	case "aws":
		return fmt.Sprintf("data \"aws_iam_policy_document\" %q {\n  statement {\n    effect    = \"Allow\"\n    actions   = [%s]\n    resources = [\"*\"] # scope writer resources via iam/terraform/aws/writer\n  }\n}\n", name, quoteList(acts))
	case "azure":
		return fmt.Sprintf("resource \"azurerm_role_definition\" %q {\n  name  = \"FinOps %s\"\n  scope = var.scope\n  permissions {\n    actions = [%s]\n  }\n  assignable_scopes = [var.scope]\n}\n", name, strings.ToUpper(mode[:1])+mode[1:], quoteList(acts))
	}
	return fmt.Sprintf("resource \"google_project_iam_custom_role\" %q {\n  role_id     = \"finops%s\"\n  title       = \"finops %s\"\n  permissions = [%s]\n}\n", name, strings.ToUpper(mode[:1])+mode[1:], mode, quoteList(acts))
}
