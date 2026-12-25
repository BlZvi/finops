package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"google.golang.org/api/impersonate"
	"google.golang.org/api/option"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/notify"
	"github.com/BlZvi/finops-dashboard/internal/providers/aws"
	"github.com/BlZvi/finops-dashboard/internal/providers/azure"
	"github.com/BlZvi/finops-dashboard/internal/providers/gcp"
)

// A one-resource operator command. Only the separately selected executor
// can stop infrastructure. No cloud mutation is reachable via HTTP.
func lifecycleCmd() *cobra.Command {
	var path, id, action, duration, executor, confirmed, audit, channel string
	var execute bool
	cmd := &cobra.Command{Use: "lifecycle", Short: "Preview one lifecycle action. Execution requires explicit approval.", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if id == "" || path == "" {
			return errors.New("--inventory and --id are required")
		}
		var snap fleet.Snapshot
		if err := readJSON(path, &snap); err != nil {
			return err
		}
		if err := snap.Prepare(nil); err != nil {
			return err
		}
		_, rows, err := snap.Analyze("1mo", 0, map[string]string{"id": id})
		if err != nil || len(rows) != 1 {
			return errors.New("expected one exact resource ID")
		}
		r := rows[0]
		plan, err := fleet.Preview(snap.AsOf, r, action, duration)
		if err != nil {
			return err
		}
		if !execute {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(plan)
		}
		if snap.Demo || confirmed != id || audit == "" || len(plan.Blocked) > 0 {
			return errors.New("approval requires a non-demo eligible resource, --confirm-id matching --id and --audit")
		}
		if action == "stop" && (executor == "" || channel != "") {
			return errors.New("stop requires a separate --executor identity and no channel")
		}
		if action != "stop" && (channel == "" || executor != "") {
			return errors.New("notification or extension requests require --send-to and no executor")
		}
		if time.Since(snap.AsOf) < 0 || time.Since(snap.AsOf) > 15*time.Minute {
			return errors.New("collect a new inventory before execution")
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 4*time.Minute)
		defer cancel()
		logFile, err := os.OpenFile(audit, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer func() { _ = logFile.Close() }()
		request := uuid.NewString()
		record := func(state string) error {
			if err := json.NewEncoder(logFile).Encode(map[string]string{"request": request, "time": time.Now().UTC().Format(time.RFC3339Nano), "state": state, "action": action, "resource": id, "executor": executor, "channel": channel, "expiry": plan.ProposedExpiry}); err != nil {
				return err
			}
			return logFile.Sync()
		}
		if err := record("operator-approved"); err != nil {
			return err
		}
		if action == "stop" {
			err = verifiedStop(ctx, snap, r, executor)
		} else {
			err = sendLifecycleRequest(ctx, channel, plan)
		}
		if err != nil {
			return errors.Join(err, record("failed-or-unconfirmed"))
		}
		if err := record("submitted"); err != nil {
			return fmt.Errorf("action submitted, audit update failed: %w", err)
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Submitted %s request %s for %s\n", action, request, r.ID)
		return err
	}}
	f := cmd.Flags()
	f.StringVar(&path, "inventory", "", "inventory JSON file")
	f.StringVar(&id, "id", "", "exact resource ID")
	f.StringVar(&action, "action", "notify", "notify, extend (Slack request), or stop")
	f.StringVar(&duration, "duration", "24h", "requested TTL extension")
	f.BoolVar(&execute, "execute", false, "submit a single explicitly approved operation")
	f.StringVar(&confirmed, "confirm-id", "", "repeat the approved resource ID")
	f.StringVar(&audit, "audit", "", "local JSONL audit file for a submitted operation")
	f.StringVar(&executor, "executor", "", "separate AWS role ARN, Azure managed identity client ID or GCP service account")
	f.StringVar(&channel, "send-to", "", "name of the configured Slack bot channel for a notification or extension request")
	return cmd
}

func sendLifecycleRequest(ctx context.Context, channel string, plan fleet.Plan) error {
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	n, err := notify.Load(ctx, st)
	if err != nil {
		return err
	}
	for _, ch := range n.Channels {
		if ch.Name == channel && ch.Kind == notify.KindSlackBot {
			return n.SendTo(ctx, channel, notify.Event{Type: notify.AllocationDigest, Severity: "info", Title: "Cloud resource review", Text: plan.Message})
		}
	}
	return errors.New("expected a named Slack bot channel")
}

func verifiedStop(ctx context.Context, snap fleet.Snapshot, r fleet.Row, executor string) error {
	verify := func(items []fleet.Resource, err error) (fleet.Resource, error) {
		if err != nil {
			return fleet.Resource{}, err
		}
		return fleet.AuthorizeStop(time.Now().UTC(), snap, r.ID, items)
	}
	switch r.Cloud {
	case "aws":
		if !regexp.MustCompile(`^[0-9]{12}$`).MatchString(r.Account) || !strings.HasPrefix(executor, "arn:aws:iam::"+r.Account+":role/") || !regexp.MustCompile(`^[a-z]{2}-[a-z]+-[0-9]+$`).MatchString(r.Location) {
			return errors.New("expected an AWS action role in the reviewed account and a valid region")
		}
		p, err := aws.NewProvider(ctx, aws.AuthConfig{RoleARN: executor, Region: r.Location})
		if err != nil {
			return err
		}
		live, err := verify(p.Inventory(ctx, r.Account, []string{r.Location}))
		if err != nil {
			return err
		}
		instance := strings.TrimPrefix(live.ID, "aws/"+r.Account+"/"+r.Location+"/instance/")
		if !regexp.MustCompile(`^i-[0-9a-f]+$`).MatchString(instance) {
			return errors.New("invalid instance ID")
		}
		_, err = ec2.NewFromConfig(p.Config()).StopInstances(ctx, &ec2.StopInstancesInput{InstanceIds: []string{instance}})
		return err
	case "azure":
		if _, err := uuid.Parse(executor); err != nil {
			return errors.New("expected a managed identity client ID")
		}
		if _, err := uuid.Parse(r.Account); err != nil {
			return errors.New("invalid subscription ID")
		}
		identity, err := azidentity.NewManagedIdentityCredential(&azidentity.ManagedIdentityCredentialOptions{ID: azidentity.ClientID(executor)})
		if err != nil {
			return err
		}
		p := azure.NewProviderWithCredential(identity, r.Account)
		live, err := verify(p.Inventory(ctx))
		if err != nil {
			return err
		}
		parts := strings.Split(strings.Trim(live.ID, "/"), "/")
		if len(parts) != 8 || !strings.EqualFold(parts[4]+"/"+parts[5]+"/"+parts[6], "providers/Microsoft.Compute/virtualMachines") || live.Created.IsZero() {
			return errors.New("missing standalone Azure VM identity")
		}
		client, err := armcompute.NewVirtualMachinesClient(r.Account, identity, nil)
		if err != nil {
			return err
		}
		_, err = client.BeginDeallocate(ctx, parts[3], parts[7], nil)
		return err
	case "gcp":
		if !regexp.MustCompile(`^[a-z0-9-]+@[a-z0-9-]+\.iam\.gserviceaccount\.com$`).MatchString(executor) {
			return errors.New("expected a GCP action service account")
		}
		source, err := impersonate.CredentialsTokenSource(ctx, impersonate.CredentialsConfig{TargetPrincipal: executor, Scopes: []string{"https://www.googleapis.com/auth/cloud-platform"}})
		if err != nil {
			return err
		}
		opt := option.WithTokenSource(source)
		p := gcp.NewProviderWithOptions(r.Account, []option.ClientOption{opt}, "")
		live, err := verify(p.Inventory(ctx))
		if err != nil {
			return err
		}
		client, err := compute.NewInstancesRESTClient(ctx, opt)
		if err != nil {
			return err
		}
		defer func() { _ = client.Close() }()
		_, err = client.Stop(ctx, &computepb.StopInstanceRequest{Project: live.Account, Zone: live.Location, Instance: live.Name})
		return err
	}
	return errors.New("unsupported cloud")
}
