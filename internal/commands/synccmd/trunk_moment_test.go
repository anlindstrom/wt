package synccmd

import "testing"

func TestTrunkMoment(t *testing.T) {
	t.Parallel()
	fold, edit := &StackOptions{Autosquash: true}, &StackOptions{Edit: "HEAD~1"}
	overview := RunOptions{Expect: "1:token", Stack: fold}
	for name, c := range map[string]struct {
		run  RunPlan
		want trunkMoment
	}{
		"plain":                           {RunPlan{}, trunkAtStart},
		"plain, overview token":           {RunPlan{opts: RunOptions{Expect: "1:token"}}, trunkAtStart},
		"stack":                           {RunPlan{opts: RunOptions{Stack: &StackOptions{}}}, trunkAtStart},
		"wt up, token":                    {RunPlan{opts: RunOptions{Expect: "1:token", planExpect: true}}, trunkAfterPlanToken},
		"fold, line not read or no layer": {RunPlan{opts: RunOptions{Stack: fold}}, trunkUnderLock},
		"fold":                            {RunPlan{opts: RunOptions{Stack: fold}, layered: true}, trunkAfterLine},
		"fold, order! commit":             {RunPlan{opts: RunOptions{Stack: fold}, layered: true, lineReorders: true}, trunkUnderLock},
		"fold, overview token":            {RunPlan{opts: overview, layered: true}, trunkAfterReadStack},
		"fold, overview token, order! commit added since": {RunPlan{opts: overview, layered: true, lineReorders: true}, trunkUnderLock},
		"fold, reorder token, order! commit gone":         {RunPlan{opts: overview, layered: true, reorderExpect: true}, trunkUnderLock},
		"nothing declared":                 {RunPlan{opts: RunOptions{Stack: fold}, undeclared: true}, trunkAtStart},
		"nothing declared, overview token": {RunPlan{opts: RunOptions{Expect: "1:token"}, undeclared: true}, trunkNever},
		"edit":                             {RunPlan{opts: RunOptions{Stack: edit}, layered: true}, trunkAfterLine},
		"edit, no layer":                   {RunPlan{opts: RunOptions{Stack: edit}}, trunkUnderLock},
	} {
		if got := c.run.trunkMoment(); got != c.want {
			t.Errorf("%s: moment %d, want %d", name, got, c.want)
		}
	}
}
