package objectstorage_test

import (
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// fakeS3Steps tracks which of the fake's requests belong to the current step
// of a Terraform test, so a step's checks count only its own requests.
type fakeS3Steps struct {
	fake *fakeObjectStorage
	// start is how many requests the fake had received when the current
	// step started.
	start int
}

// begin marks the start of a step. Every step must call it in PreConfig,
// directly or through inStep.
func (s *fakeS3Steps) begin() {
	s.start = len(s.fake.requests())
}

// requests returns the requests the fake has received since the current step
// started.
func (s *fakeS3Steps) requests() []fakeS3Request {
	return s.fake.requests()[s.start:]
}

// inStep marks the request boundary after the step's PreConfig and before
// the optional setup. The step's own Check runs before the added checks.
func (s *fakeS3Steps) inStep(step resource.TestStep, setup func(), checks ...resource.TestCheckFunc) resource.TestStep {
	preConfig := step.PreConfig
	step.PreConfig = func() {
		if preConfig != nil {
			preConfig()
		}
		s.begin()
		if setup != nil {
			setup()
		}
	}
	if len(checks) > 0 {
		if step.Check != nil {
			checks = append([]resource.TestCheckFunc{step.Check}, checks...)
		}
		step.Check = resource.ComposeAggregateTestCheckFunc(checks...)
	}

	return step
}
