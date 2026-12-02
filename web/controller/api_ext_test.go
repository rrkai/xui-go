package controller

import (
	"encoding/json"
	"testing"
)

func TestRuleFormToModel(t *testing.T) {
	idx := 2
	f := ruleForm{Rule: json.RawMessage(`{"type":"field","ruleTag":"r1","inboundTag":["in"],"outboundTag":"out"}`), Index: &idx}
	r, index, err := f.toModel()
	if err != nil {
		t.Fatal(err)
	}
	if r.Tag != "r1" || index != 2 {
		t.Fatalf("tag=%q index=%d", r.Tag, index)
	}
	var obj map[string]interface{}
	_ = json.Unmarshal([]byte(r.RawJson), &obj)
	if _, ok := obj["ruleTag"]; ok {
		t.Fatal("ruleTag must be stripped from rawJson")
	}

	f = ruleForm{Tag: "explicit", RawJson: `{"type":"field","ruleTag":"ignored","outboundTag":"out","port":"443"}`}
	r, index, err = f.toModel()
	if err != nil || r.Tag != "explicit" || index != -1 {
		t.Fatalf("tag=%q index=%d err=%v", r.Tag, index, err)
	}

	if _, _, err = (&ruleForm{}).toModel(); err == nil {
		t.Fatal("empty rule must fail")
	}
	if _, _, err = (&ruleForm{RawJson: "{bad"}).toModel(); err == nil {
		t.Fatal("invalid json must fail")
	}
}
