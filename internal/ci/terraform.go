package ci

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

// Only resource_changes describes both sides. In particular, planned_values,
// drift and prior_state contain overlapping data and can contain secrets.
type plan struct {
	Version  string            `json:"format_version"`
	Complete *bool             `json:"complete"`
	Errored  bool              `json:"errored"`
	Deferred []json.RawMessage `json:"deferred_changes"`
	Changes  []struct {
		Address string
		Mode    string
		Type    string
		Deposed string
		Change  struct {
			Actions []string
			Before  attrs
			After   attrs
			Unknown attrs `json:"after_unknown"`
		}
	} `json:"resource_changes"`
}

type attrs map[string]any

func (a attrs) text(field string) string {
	s, _ := a[field].(string)
	return strings.TrimSpace(s)
}
func (a attrs) number(field string) float64 {
	n, _ := a[field].(float64)
	if n <= 0 || math.Trunc(n) != n || n > math.MaxInt32 {
		return 0
	}
	return n
}
func (a attrs) tags(field string) map[string]string {
	m, _ := a[field].(map[string]any)
	tags := map[string]string{}
	for key, value := range m {
		if v, ok := value.(string); ok {
			tags[key] = v
		}
	}
	return fleet.SelectTags(tags)
}
func (a attrs) blocks(field string) []attrs {
	s, _ := a[field].([]any)
	var blocks []attrs
	for _, item := range s {
		block, _ := item.(map[string]any)
		blocks = append(blocks, attrs(block))
	}
	return blocks
}

func lastSegment(s string) string {
	return s[strings.LastIndex(s, "/")+1:]
}

var awsZone = regexp.MustCompile(`^([a-z]{2}(-[a-z]+)+-[0-9]+)[a-z]$`)
var resourceType = regexp.MustCompile(`^[a-z][a-z_0-9]*$`)

func (o Options) addResource(in *input, id, typ string, a attrs, created bool) error {
	r := fleet.Resource{ID: id, Tags: a.tags("tags"), Defaults: a.tags("tags_all"), Kind: "VM", State: "running"}
	if created {
		r.Created = in.AsOf
	} else {
		r.Created, _ = time.Parse(time.RFC3339, first(a.text("creation_timestamp"), a.text("time_created")))
	}
	switch typ {
	case "aws_instance", "aws_ebs_volume":
		r.Cloud, r.Location, r.Account = "aws", a.text("region"), a.text("account_id")
		if m := awsZone.FindStringSubmatch(a.text("availability_zone")); r.Location == "" && m != nil {
			r.Location = m[1]
		}
		r.Class = a.text("instance_type")
		if typ == "aws_ebs_volume" {
			r = disk(r, a)
		} else if r.Class != "" {
			if len(a.blocks("instance_market_options")) != 0 {
				r.Class += "/market"
			}
			if t := a.text("tenancy"); t != "" && t != "default" {
				r.Class += "/" + t
			}
		}
	case "azurerm_linux_virtual_machine", "azurerm_windows_virtual_machine", "azurerm_managed_disk":
		r.Cloud, r.Location, r.Account = "azure", a.text("location"), a.text("subscription_id")
		if typ == "azurerm_managed_disk" {
			r = disk(r, a)
		} else if size := a.text("size"); size != "" {
			os := "Linux"
			if typ == "azurerm_windows_virtual_machine" {
				os = "Windows"
			}
			r.Class = size + "/" + first(a.text("priority"), "Regular") + "/" + os
		}
	case "google_compute_instance", "google_compute_disk":
		r.Cloud, r.Location, r.Account = "gcp", lastSegment(a.text("zone")), a.text("project")
		r.Tags, r.Defaults = a.tags("labels"), a.tags("terraform_labels")
		if typ == "google_compute_disk" {
			r = disk(r, a)
		} else {
			r.Class = lastSegment(a.text("machine_type"))
			for _, s := range a.blocks("scheduling") {
				if r.Class != "" && (s["preemptible"] == true || s.text("provisioning_model") == "SPOT") {
					r.Class += "/spot"
				}
			}
		}
	default:
		in.unsupported = append(in.unsupported, id)
		return nil
	}
	r.Account = first(o.Account, r.Account)
	r.Location = first(o.Location, r.Location)
	if r.Account == "" {
		return fmt.Errorf("%s lacks a billing scope, specify --account", id)
	}
	in.Resources = append(in.Resources, r)
	if r.Kind != "VM" {
		return nil
	}
	// A separately managed disk is its own resource change. Price only
	// provisioned inline disks here, never references to existing volumes.
	for _, field := range []string{"root_block_device", "ebs_block_device", "os_disk", "boot_disk"} {
		for i, b := range a.blocks(field) {
			if field == "boot_disk" {
				params := b.blocks("initialize_params")
				if len(params) == 0 && b.text("source") != "" {
					continue
				}
				if len(params) == 1 {
					b = params[0]
				} else {
					b = nil
				}
			}
			child := disk(r, b)
			child.ID = fmt.Sprintf("%s.%s[%d]", id, field, i)
			// Inline disks are components of the declared VM. Run policy
			// once on the parent, while including disk prices in both totals.
			in.components[child.ID] = true
			in.Resources = append(in.Resources, child)
		}
	}
	return nil
}

func first(values ...string) string {
	for _, s := range values {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func disk(r fleet.Resource, a attrs) fleet.Resource {
	r.Kind, r.State, r.Class = "Disk", "provisioned", ""
	switch r.Cloud {
	case "aws":
		r.Class = first(a.text("volume_type"), a.text("type"))
		r.GiB = max(a.number("volume_size"), a.number("size"))
		if n := a.number("iops"); n > 0 && r.Class != "" {
			r.Class += fmt.Sprintf("/%.0f-iops", n)
		}
		if n := a.number("throughput"); n > 0 && r.Class != "" {
			r.Class += fmt.Sprintf("/%.0f-MBps", n)
		}
	case "azure":
		r.GiB = a.number("disk_size_gb")
		if class := a.text("storage_account_type"); class != "" {
			r.Class = fmt.Sprintf("%s/%.0f-GiB", class, r.GiB)
			if tier := a.text("tier"); tier != "" {
				r.Class += "/" + tier
			}
			if a["on_demand_bursting_enabled"] == true {
				r.Class += "/bursting"
			}
		}
	case "gcp":
		r.Class = lastSegment(a.text("type"))
		r.GiB = a.number("size")
	}
	if r.GiB == 0 {
		r.Class = "" // Unknown volume size can never match a valid rate.
	}
	return r
}

// Plan never prints arbitrary addresses, values or decoding errors. Numeric
// indexes refer back to resource_changes even for modules and deposed objects.
func (o Options) Plan(src io.Reader, now time.Time) (Report, error) {
	var p plan
	d := json.NewDecoder(src)
	if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || !strings.HasPrefix(p.Version, "1.") || p.Changes == nil {
		return Report{}, fmt.Errorf("expected terraform show -json plan format 1.x with resource_changes")
	}
	if p.Errored || p.Complete != nil && !*p.Complete || len(p.Deferred) > 0 {
		return Report{}, fmt.Errorf("the Terraform plan is incomplete, deferred or errored")
	}
	base := fleet.Snapshot{AsOf: now.UTC(), Source: "Terraform resource changes"}
	before, after := input{base, []string{}, map[string]bool{}}, input{base, []string{}, map[string]bool{}}
	seen := map[[2]string]bool{}
	for i, c := range p.Changes {
		if c.Mode == "data" {
			continue
		}
		key := [2]string{c.Address, c.Deposed}
		if c.Mode != "managed" || c.Address == "" || seen[key] || !resourceType.MatchString(c.Type) {
			return Report{}, fmt.Errorf("invalid or duplicate resource change at index %d", i)
		}
		seen[key] = true
		id := fmt.Sprintf("[%d] %s", i, c.Type)
		a, b := c.Change.Before, c.Change.After
		var create, del bool
		switch strings.Join(c.Change.Actions, ",") {
		case "create":
			create = true
		case "delete":
			del = true
		case "no-op", "update", "delete,create", "create,delete":
		default:
			return Report{}, fmt.Errorf("unsupported action at index %d", i)
		}
		if (a == nil) != create || (b == nil) != del {
			return Report{}, fmt.Errorf("inconsistent before or after values at index %d", i)
		}
		if a != nil {
			if err := o.addResource(&before, id, c.Type, a, false); err != nil {
				return Report{}, err
			}
		}
		if b != nil {
			for name, unknown := range c.Change.Unknown {
				if unknown == true {
					delete(b, name)
					switch name {
					case "root_block_device", "ebs_block_device", "os_disk", "boot_disk":
						after.unsupported = append(after.unsupported, id+"."+name)
					}
				}
			}
			if err := o.addResource(&after, id, c.Type, b, create || len(c.Change.Actions) == 2); err != nil {
				return Report{}, err
			}
		}
	}
	return o.report(&before, after, nil)
}
