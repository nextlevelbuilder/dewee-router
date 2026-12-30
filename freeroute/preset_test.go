package freeroute_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/nextlevelbuilder/dewee-router/freeroute"
)

func ExampleModels() {
	for _, model := range freeroute.Models() {
		fmt.Println(model)
	}
	// Output:
	// z-ai/glm-5.3:free
	// nvidia/nemotron-3.5-lightning:free
	// google/gemma-4-31b-it:free
	// openrouter/free
}

func TestPlan(t *testing.T) {
	all := freeroute.Models()
	if err := freeroute.ValidatePlan(all); err != nil {
		t.Fatal(err)
	}
	for _, model := range all {
		if !freeroute.IsFreeModel(model) || freeroute.ValidatePlan([]string{model}) != nil {
			t.Fatalf("valid target rejected: %q", model)
		}
	}
	unsafe := [][]string{
		nil, {""}, {freeroute.Alias}, {"x/y:free"}, {"openrouter/auto"},
		{all[0], all[0]}, {all[1], all[0]}, {freeroute.FinalModel, all[1]},
		append(slices.Clone(all), "paid/model"), {all[0] + ":online"},
	}
	for _, plan := range unsafe {
		if err := freeroute.ValidatePlan(plan); err == nil {
			t.Errorf("accepted invalid plan %v", plan)
		}
	}
	all[0] = "paid/model"
	if freeroute.IsFreeModel(all[0]) {
		t.Fatal("caller changed the preset")
	}
}

func TestPreferences(t *testing.T) {
	p := freeroute.Preferences()
	p["zdr"] = false
	p["max_price"].(map[string]int)["prompt"]++
	const want = `{"max_price":{"prompt":0,"completion":0,"request":0,"image":0},"zdr":true,"data_collection":"deny","allow_fallbacks":false,"require_parameters":true}`
	b, err := json.Marshal(freeroute.Preferences())
	if err != nil {
		t.Fatal(err)
	}
	var gotJSON, wantJSON any
	if json.Unmarshal(b, &gotJSON) != nil || json.Unmarshal([]byte(want), &wantJSON) != nil || !reflect.DeepEqual(gotJSON, wantJSON) {
		t.Fatalf("policy changed: %s", b)
	}
}

func TestRefusals(t *testing.T) {
	for _, status := range []int{0, 200, 400, 401, 402, 403, 404, 408, 422, 429, 500, 502, 503, 504} {
		for _, attributed := range []bool{true, false} {
			want := status == 404 || status == 503 || (status == 429 && attributed)
			if freeroute.CanAdvance(status, false, attributed) != want || freeroute.CanAdvance(status, true, attributed) {
				t.Errorf("unexpected decision for status %d, provider-limited %v", status, attributed)
			}
		}
	}
}

func BenchmarkValidatePlan(b *testing.B) {
	plan := freeroute.Models()
	b.ReportAllocs()
	for b.Loop() {
		if err := freeroute.ValidatePlan(plan); err != nil {
			b.Fatal(err)
		}
	}
}
