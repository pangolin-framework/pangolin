package workflow

import "testing"

func TestStepSpecValueContract(t *testing.T) {
	original := StepSpec{"start", "task", "approve", "", "", "", 0, "", 0, ""}
	equivalent := StepSpec{Name: "start", Kind: "task", Activity: "approve"}
	index := map[StepSpec]int{original: 1}
	if original != equivalent || index[equivalent] != 1 {
		t.Fatal("step value changed")
	}
}
