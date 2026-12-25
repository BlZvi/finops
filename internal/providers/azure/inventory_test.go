package azure

import (
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"testing"
)

func TestInventoryVMSubscriptionAndPowerState(t *testing.T) {
	vm := &armcompute.VirtualMachine{ID: toPtr("/subscriptions/test/resourceGroups/group/providers/Microsoft.Compute/virtualMachines/node"), Name: toPtr("node"), Location: toPtr("eastus"), Tags: map[string]*string{"aks-managed-cluster-name": toPtr("lab"), "Owner": toPtr("alex"), "private": toPtr("secret")}, Properties: &armcompute.VirtualMachineProperties{InstanceView: &armcompute.VirtualMachineInstanceView{}}}
	for _, state := range []string{"stopped", "deallocated", "running"} {
		vm.Properties.InstanceView.Statuses = []*armcompute.InstanceViewStatus{{Code: toPtr("PowerState/" + state)}}
		r, err := azureVM("test", vm)
		if err != nil || r.State != state || !r.Managed || r.Cluster != "lab" || r.Tags["Owner"] != "alex" || len(r.Tags) != 1 {
			t.Fatalf("%+v %v", r, err)
		}
	}
	if _, err := azureVM("other", vm); err == nil {
		t.Fatal("accepted incorrect subscription")
	}
}
