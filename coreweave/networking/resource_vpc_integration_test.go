package networking_test

import (
	"fmt"
	"testing"

	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func TestVpcEmptyIngressEgress(t *testing.T) {
	startPrefixTypeServer(t)

	const address = "coreweave_networking_vpc.test"
	ingress := tfjsonpath.New("ingress").AtMapKey("disable_public_services")
	egress := tfjsonpath.New("egress").AtMapKey("disable_public_access")
	step := func(in, out string, action plancheck.ResourceActionType, wantIn, wantOut bool) resource.TestStep {
		return resource.TestStep{
			Config: fmt.Sprintf(`
resource "coreweave_networking_vpc" "test" {
  name    = "empty-ingress-egress"
  zone    = "US-LAB-01A"
  ingress = %s
  egress  = %s
}
`, in, out),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(address, action),
					plancheck.ExpectKnownValue(address, ingress, knownvalue.Bool(wantIn)),
					plancheck.ExpectKnownValue(address, egress, knownvalue.Bool(wantOut)),
				},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(address, ingress, knownvalue.Bool(wantIn)),
				statecheck.ExpectKnownValue(address, egress, knownvalue.Bool(wantOut)),
			},
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			step("{}", "{}", plancheck.ResourceActionCreate, false, false),
			step("{ disable_public_services = true }", "{ disable_public_access = true }", plancheck.ResourceActionUpdate, true, true),
			step("{}", "{ disable_public_access = true }", plancheck.ResourceActionUpdate, false, true),
			step("{}", "{}", plancheck.ResourceActionUpdate, false, false),
		},
	})
}
