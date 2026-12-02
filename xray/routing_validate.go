package xray

import (
	"encoding/json"
	"regexp"

	"github.com/alireza0/x-ui/util/common"

	"github.com/xtls/xray-core/app/router"
	"github.com/xtls/xray-core/common/geodata"
	"github.com/xtls/xray-core/infra/conf"
)

// ValidateRoutingRules mirrors the checks xray-core runs when it loads rules,
// without registering matchers in xray's global geodata registries (which never
// release them). A rejected rule must be caught here: once the panel starts
// deleting runtime rules, a failure leaves Xray with a partial rule set.
func ValidateRoutingRules(ruleJSONs [][]byte, balancerTags map[string]bool) error {
	ensureGeodataAssetPath()
	seen := make(map[string]bool, len(ruleJSONs))
	for i, ruleJSON := range ruleJSONs {
		built, err := (&conf.RouterConfig{RuleList: []json.RawMessage{ruleJSON}}).Build()
		if err != nil {
			return common.NewErrorf("routing rule #%d is invalid: %v", i+1, err)
		}
		if len(built.Rule) != 1 {
			return common.NewErrorf("routing rule #%d is empty", i+1)
		}
		if err := validateBuiltRule(built.Rule[0], balancerTags); err != nil {
			return common.NewErrorf("routing rule #%d (%s) is invalid: %v", i+1, built.Rule[0].GetRuleTag(), err)
		}
		if tag := built.Rule[0].GetRuleTag(); tag != "" {
			if seen[tag] {
				return common.NewErrorf("routing rule #%d: duplicate ruleTag %s", i+1, tag)
			}
			seen[tag] = true
		}
	}
	return nil
}

func validateBuiltRule(rr *router.RoutingRule, balancerTags map[string]bool) error {
	if bt := rr.GetBalancingTag(); bt != "" && !balancerTags[bt] {
		return common.NewErrorf("balancer %s not found", bt)
	}
	for _, d := range rr.GetDomain() {
		if c := d.GetCustom(); c != nil && c.GetType() == geodata.Domain_Regex {
			if _, err := regexp.Compile(c.GetValue()); err != nil {
				return common.NewErrorf("bad domain regexp %q: %v", c.GetValue(), err)
			}
		}
	}
	// xray-core compiles attrs with regexp.MustCompile, so a bad pattern would panic the core.
	for key, value := range rr.GetAttributes() {
		if _, err := regexp.Compile(value); err != nil {
			return common.NewErrorf("bad attrs regexp for %s: %v", key, err)
		}
	}
	if len(rr.GetInboundTag()) == 0 && len(rr.GetNetworks()) == 0 && len(rr.GetProtocol()) == 0 &&
		rr.GetPortList() == nil && rr.GetSourcePortList() == nil && rr.GetLocalPortList() == nil &&
		rr.GetVlessRouteList() == nil && len(rr.GetUserEmail()) == 0 && len(rr.GetAttributes()) == 0 &&
		len(rr.GetIp()) == 0 && len(rr.GetSourceIp()) == 0 && len(rr.GetLocalIp()) == 0 &&
		len(rr.GetDomain()) == 0 && len(rr.GetProcess()) == 0 {
		return common.NewError("rule has no effective fields")
	}
	return nil
}
