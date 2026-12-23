package service

import (
	"encoding/json"
	"fmt"
	"sync"

	"github.com/alireza0/x-ui/database"
	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/logger"
	"github.com/alireza0/x-ui/util/common"
	"github.com/alireza0/x-ui/xray"

	"gorm.io/gorm"
)

type RoutingRuleService struct {
	xrayApi        xray.XrayAPI
	settingService SettingService
}

func (s *RoutingRuleService) GetAllRules() ([]*model.RoutingRule, error) {
	db := database.GetDB()
	var rules []*model.RoutingRule
	err := db.Model(model.RoutingRule{}).Order("sort asc, id asc").Find(&rules).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	return rules, nil
}

func (s *RoutingRuleService) GetRoutingMeta() (map[string]interface{}, error) {
	templateConfig, err := s.settingService.GetXrayConfigTemplate()
	if err != nil {
		return nil, err
	}
	var cfg map[string]interface{}
	if err := json.Unmarshal([]byte(templateConfig), &cfg); err != nil {
		return nil, err
	}
	routing, _ := cfg["routing"].(map[string]interface{})
	meta := map[string]interface{}{
		"domainStrategy": "AsIs",
		"balancers":      []interface{}{},
	}
	if routing == nil {
		return meta, nil
	}
	if ds, ok := routing["domainStrategy"].(string); ok {
		meta["domainStrategy"] = ds
	}
	if balancers, ok := routing["balancers"]; ok {
		meta["balancers"] = balancers
	}
	return meta, nil
}

// GetTemplateInboundTags returns the tags that act as inbounds in routing but
// come from the xray template: its own inbounds and the DNS module's tag.
func (s *RoutingRuleService) GetTemplateInboundTags() ([]string, error) {
	templateConfig, err := s.settingService.GetXrayConfigTemplate()
	if err != nil {
		return nil, err
	}
	var cfg struct {
		Inbounds []struct {
			Tag string `json:"tag"`
		} `json:"inbounds"`
		DNS *struct {
			Tag string `json:"tag"`
		} `json:"dns"`
	}
	if err := json.Unmarshal([]byte(templateConfig), &cfg); err != nil {
		return nil, err
	}
	tags := []string{}
	for _, inbound := range cfg.Inbounds {
		if inbound.Tag != "" {
			tags = append(tags, inbound.Tag)
		}
	}
	if cfg.DNS != nil && cfg.DNS.Tag != "" {
		tags = append(tags, cfg.DNS.Tag)
	}
	return tags, nil
}

// routingRuleMu serializes every delete-all/add-all pass over the runtime rules;
// interleaved passes would leave duplicated or misordered rules in Xray.
var routingRuleMu sync.Mutex

func (s *RoutingRuleService) templateBalancerTags() (map[string]bool, error) {
	meta, err := s.GetRoutingMeta()
	if err != nil {
		return nil, err
	}
	tags := make(map[string]bool)
	list, _ := meta["balancers"].([]interface{})
	for _, item := range list {
		if b, ok := item.(map[string]interface{}); ok {
			if tag, _ := b["tag"].(string); tag != "" {
				tags[tag] = true
			}
		}
	}
	return tags, nil
}

func (s *RoutingRuleService) validateRules(rules []*model.RoutingRule) ([][]byte, error) {
	ruleJSONs := make([][]byte, 0, len(rules))
	for _, r := range rules {
		ruleJSON, err := r.RuleJSON()
		if err != nil {
			return nil, err
		}
		ruleJSONs = append(ruleJSONs, ruleJSON)
	}
	balancerTags, err := s.templateBalancerTags()
	if err != nil {
		return nil, err
	}
	if err := xray.ValidateRoutingRules(ruleJSONs, balancerTags); err != nil {
		return nil, err
	}
	return ruleJSONs, nil
}

// SaveAllRules replaces the whole set of routing rules at once.
// Rules are validated before any runtime rule is removed, then pushed to the
// running xray-core and persisted. The slice order defines the priority.
func (s *RoutingRuleService) SaveAllRules(rules []*model.RoutingRule) (bool, error) {
	if err := normalizeRules(rules); err != nil {
		return false, err
	}
	if _, err := s.validateRules(rules); err != nil {
		return false, err
	}
	routingRuleMu.Lock()
	defer routingRuleMu.Unlock()
	return s.saveAllRulesLocked(rules)
}

func (s *RoutingRuleService) GetRuleByTag(tag string) (*model.RoutingRule, error) {
	rule := &model.RoutingRule{}
	if err := database.GetDB().Model(model.RoutingRule{}).Where("tag = ?", tag).First(rule).Error; err != nil {
		if database.IsNotFound(err) {
			return nil, common.NewError("routing rule not found:", tag)
		}
		return nil, err
	}
	return rule, nil
}

// AddRule inserts one rule at index (negative or past the end appends) and
// hot-applies the whole list, keeping every other rule untouched.
func (s *RoutingRuleService) AddRule(rule *model.RoutingRule, index int) (*model.RoutingRule, bool, error) {
	return s.editRules(func(rules []*model.RoutingRule) ([]*model.RoutingRule, error) {
		if index < 0 || index > len(rules) {
			index = len(rules)
		}
		out := make([]*model.RoutingRule, 0, len(rules)+1)
		out = append(out, rules[:index]...)
		out = append(out, rule)
		return append(out, rules[index:]...), nil
	}, rule)
}

// UpdateRule replaces the rule content of tag in place; index >= 0 also moves it.
func (s *RoutingRuleService) UpdateRule(tag string, rule *model.RoutingRule, index int) (*model.RoutingRule, bool, error) {
	if rule.Tag == "" {
		rule.Tag = tag
	}
	return s.editRules(func(rules []*model.RoutingRule) ([]*model.RoutingRule, error) {
		pos := findRuleIndex(rules, tag)
		if pos < 0 {
			return nil, common.NewError("routing rule not found:", tag)
		}
		rules = append(rules[:pos], rules[pos+1:]...)
		if index < 0 || index > len(rules) {
			index = pos
			if index > len(rules) {
				index = len(rules)
			}
		}
		out := make([]*model.RoutingRule, 0, len(rules)+1)
		out = append(out, rules[:index]...)
		out = append(out, rule)
		return append(out, rules[index:]...), nil
	}, rule)
}

func (s *RoutingRuleService) DelRule(tag string) (bool, error) {
	_, needRestart, err := s.editRules(func(rules []*model.RoutingRule) ([]*model.RoutingRule, error) {
		pos := findRuleIndex(rules, tag)
		if pos < 0 {
			return nil, common.NewError("routing rule not found:", tag)
		}
		return append(rules[:pos], rules[pos+1:]...), nil
	}, nil)
	return needRestart, err
}

// editRules runs read-modify-write under routingRuleMu so concurrent single
// rule calls cannot overwrite each other.
func (s *RoutingRuleService) editRules(edit func([]*model.RoutingRule) ([]*model.RoutingRule, error), result *model.RoutingRule) (*model.RoutingRule, bool, error) {
	routingRuleMu.Lock()
	defer routingRuleMu.Unlock()
	current, err := s.GetAllRules()
	if err != nil {
		return nil, false, err
	}
	rules, err := edit(current)
	if err != nil {
		return nil, false, err
	}
	if err := normalizeRules(rules); err != nil {
		return nil, false, err
	}
	if _, err := s.validateRules(rules); err != nil {
		return nil, false, err
	}
	needRestart, err := s.saveAllRulesLocked(rules)
	return result, needRestart, err
}

func findRuleIndex(rules []*model.RoutingRule, tag string) int {
	for i, r := range rules {
		if r.Tag == tag {
			return i
		}
	}
	return -1
}

// saveAllRulesLocked expects normalized, validated rules and routingRuleMu held.
func (s *RoutingRuleService) saveAllRulesLocked(rules []*model.RoutingRule) (bool, error) {
	ruleJSONs := make([][]byte, 0, len(rules))
	for _, r := range rules {
		ruleJSON, err := r.RuleJSON()
		if err != nil {
			return false, err
		}
		ruleJSONs = append(ruleJSONs, ruleJSON)
	}

	type ruleSnapshot struct {
		canonical string
		sort      int
	}
	oldRules, err := s.GetAllRules()
	if err != nil {
		return false, err
	}
	oldByTag := make(map[string]ruleSnapshot, len(oldRules))
	for _, r := range oldRules {
		oldByTag[r.Tag] = ruleSnapshot{canonical: canonicalRule(r.RawJson), sort: r.Sort}
	}

	needRestart := false
	if p != nil && p.IsRunning() {
		if err := s.xrayApi.Init(p.GetAPIAddr()); err != nil {
			return true, err
		}
		defer s.xrayApi.Close()

		oldTags, err := s.loadDbRuleTags()
		if err != nil {
			return true, err
		}
		for _, tag := range oldTags {
			if err := s.xrayApi.DelRule(tag); err != nil {
				logger.Debug("Unable to delete routing rule by api:", err)
				needRestart = true
			}
		}
		for _, ruleJSON := range ruleJSONs {
			if err := s.xrayApi.AddRule(ruleJSON, true); err != nil {
				// Old runtime rules are already gone: keep the database untouched and
				// restart so the previous (still stored) rules get restored.
				logger.Warning("Unable to apply routing rule by api, falling back to restart:", err)
				isNeedXrayRestart.Store(true)
				return true, err
			}
		}
	}

	db := database.GetDB()
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("1 = 1").Delete(&model.RoutingRule{}).Error; err != nil {
			return err
		}
		for _, r := range rules {
			if err := tx.Create(r).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return true, err
	}

	stateService := &SyncStateService{}
	newTags := make(map[string]bool, len(rules))
	for _, r := range rules {
		newTags[r.Tag] = true
		old, ok := oldByTag[r.Tag]
		if !ok || old.canonical != canonicalRule(r.RawJson) || old.sort != r.Sort {
			stateService.Touch(SyncKindRule, r.Tag, false)
		}
	}
	for tag := range oldByTag {
		if !newTags[tag] {
			stateService.Touch(SyncKindRule, tag, true)
		}
	}
	return needRestart, nil
}

func balancerTagsFromRouting(routing map[string]json.RawMessage) map[string]bool {
	tags := make(map[string]bool)
	raw, ok := routing["balancers"]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return tags
	}
	var balancers []json.RawMessage
	if err := json.Unmarshal(raw, &balancers); err != nil {
		return tags
	}
	for _, item := range balancers {
		var shape struct {
			Tag string `json:"tag"`
		}
		if json.Unmarshal(item, &shape) == nil && shape.Tag != "" {
			tags[shape.Tag] = true
		}
	}
	return tags
}

func (s *RoutingRuleService) ReplaceBalancerTag(oldTag, newTag string) error {
	if oldTag == "" || newTag == "" || oldTag == newTag {
		return nil
	}
	routingRuleMu.Lock()
	defer routingRuleMu.Unlock()

	rules, err := s.GetAllRules()
	if err != nil {
		return err
	}
	changedRules := make([]*model.RoutingRule, 0)
	for _, r := range rules {
		var raw map[string]json.RawMessage
		if json.Unmarshal([]byte(r.RawJson), &raw) != nil {
			continue
		}
		var bt string
		if b, ok := raw["balancerTag"]; !ok || json.Unmarshal(b, &bt) != nil || bt != oldTag {
			continue
		}
		tagRaw, err := json.Marshal(newTag)
		if err != nil {
			return err
		}
		raw["balancerTag"] = tagRaw
		newRaw, err := json.Marshal(raw)
		if err != nil {
			return err
		}
		r.RawJson = string(newRaw)
		changedRules = append(changedRules, r)
	}
	if len(changedRules) == 0 {
		return nil
	}

	templateConfig, err := s.settingService.GetXrayConfigTemplate()
	if err != nil {
		return err
	}
	var template map[string]json.RawMessage
	if err := json.Unmarshal([]byte(templateConfig), &template); err != nil {
		return err
	}
	routing := make(map[string]json.RawMessage)
	if raw, ok := template["routing"]; ok && len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &routing); err != nil {
			return err
		}
	}
	var balancers []json.RawMessage
	if raw, ok := routing["balancers"]; ok && len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &balancers); err != nil {
			return err
		}
	}
	oldIdx := -1
	newExists := false
	for i, item := range balancers {
		var shape struct {
			Tag string `json:"tag"`
		}
		if json.Unmarshal(item, &shape) != nil {
			continue
		}
		if shape.Tag == oldTag {
			oldIdx = i
		}
		if shape.Tag == newTag {
			newExists = true
		}
	}
	templateChanged := false
	var newTemplate []byte
	if oldIdx >= 0 {
		if newExists {
			return common.NewError("balancer tag already exists:", newTag)
		}
		var bm map[string]json.RawMessage
		if err := json.Unmarshal(balancers[oldIdx], &bm); err != nil {
			return err
		}
		tagRaw, err := json.Marshal(newTag)
		if err != nil {
			return err
		}
		bm["tag"] = tagRaw
		updated, err := json.Marshal(bm)
		if err != nil {
			return err
		}
		balancers[oldIdx] = updated
		balancersRaw, err := json.Marshal(balancers)
		if err != nil {
			return err
		}
		routing["balancers"] = balancersRaw
		routingRaw, err := json.Marshal(routing)
		if err != nil {
			return err
		}
		template["routing"] = routingRaw
		newTemplate, err = json.MarshalIndent(template, "", "  ")
		if err != nil {
			return err
		}
		xrayCfg := &xray.Config{}
		if err := json.Unmarshal(newTemplate, xrayCfg); err != nil {
			return common.NewError("xray template config invalid:", err)
		}
		if err := xray.CheckTemplateForCore(newTemplate); err != nil {
			return err
		}
		templateChanged = true
	} else if !newExists {
		return common.NewError("balancer not found:", oldTag)
	}

	ruleJSONs := make([][]byte, 0, len(rules))
	ruleObjs := make([]interface{}, 0, len(rules))
	for _, r := range rules {
		ruleJSON, err := r.RuleJSON()
		if err != nil {
			return err
		}
		ruleJSONs = append(ruleJSONs, ruleJSON)
		var obj interface{}
		if err := json.Unmarshal(ruleJSON, &obj); err != nil {
			return err
		}
		ruleObjs = append(ruleObjs, obj)
	}
	if err := xray.ValidateRoutingRules(ruleJSONs, balancerTagsFromRouting(routing)); err != nil {
		return err
	}

	rulesRaw, err := json.Marshal(ruleObjs)
	if err != nil {
		return err
	}
	routing["rules"] = rulesRaw
	routingJSON, err := json.Marshal(routing)
	if err != nil {
		return err
	}

	if p != nil && p.IsRunning() {
		if err := s.xrayApi.Init(p.GetAPIAddr()); err != nil {
			isNeedXrayRestart.Store(true)
			return err
		}
		defer s.xrayApi.Close()
		if err := s.xrayApi.SetRoutingConfig(routingJSON); err != nil {
			logger.Warning("Unable to replace routing config by api, falling back to restart:", err)
			isNeedXrayRestart.Store(true)
			return err
		}
	}

	db := database.GetDB()
	err = db.Transaction(func(tx *gorm.DB) error {
		for _, r := range changedRules {
			if err := tx.Save(r).Error; err != nil {
				return err
			}
		}
		if !templateChanged {
			return nil
		}
		setting := &model.Setting{}
		err := tx.Model(model.Setting{}).Where("key = ?", "xrayTemplateConfig").First(setting).Error
		if database.IsNotFound(err) {
			return tx.Create(&model.Setting{Key: "xrayTemplateConfig", Value: string(newTemplate)}).Error
		}
		if err != nil {
			return err
		}
		setting.Value = string(newTemplate)
		return tx.Save(setting).Error
	})
	if err != nil {
		isNeedXrayRestart.Store(true)
		return err
	}
	stateService := &SyncStateService{}
	for _, r := range changedRules {
		stateService.Touch(SyncKindRule, r.Tag, false)
	}
	return nil
}

func (s *RoutingRuleService) BuildDbRulesArray() ([]interface{}, error) {
	rules, err := s.GetAllRules()
	if err != nil {
		return nil, err
	}
	result := make([]interface{}, 0, len(rules))
	for _, r := range rules {
		ruleJSON, err := r.RuleJSON()
		if err != nil {
			continue
		}
		var obj interface{}
		if json.Unmarshal(ruleJSON, &obj) == nil {
			result = append(result, obj)
		}
	}
	return result, nil
}

func (s *RoutingRuleService) loadDbRuleTags() ([]string, error) {
	rules, err := s.GetAllRules()
	if err != nil {
		return nil, err
	}
	tags := make([]string, 0, len(rules))
	for _, r := range rules {
		tags = append(tags, routingRuleTag(r))
	}
	return tags, nil
}

func routingRuleTag(rule *model.RoutingRule) string {
	if rule.Tag != "" {
		return rule.Tag
	}
	return fmt.Sprintf("rule-%d", rule.Id)
}

func normalizeRules(rules []*model.RoutingRule) error {
	used := make(map[string]bool)
	for _, r := range rules {
		if r.Tag == "" {
			continue
		}
		if used[r.Tag] {
			return common.NewError("Tag already exists:", r.Tag)
		}
		used[r.Tag] = true
	}

	counter := 1
	for i, r := range rules {
		r.Id = 0
		r.Sort = i
		if r.Tag == "" {
			for {
				candidate := fmt.Sprintf("rule-%d", counter)
				counter++
				if !used[candidate] {
					r.Tag = candidate
					used[candidate] = true
					break
				}
			}
		}
	}
	for _, r := range rules {
		if _, err := r.RuleJSON(); err != nil {
			return err
		}
	}
	return nil
}

// ReplaceRulesToDB stores the rules without touching the running Xray
// instance. Node sync uses it so a failed live update cannot leave the
// database behind; the caller falls back to a restart in that case.
// The caller must hold routingRuleMu.
func (s *RoutingRuleService) ReplaceRulesToDB(rules []*model.RoutingRule) error {
	if err := normalizeRules(rules); err != nil {
		return err
	}
	if _, err := s.validateRules(rules); err != nil {
		return err
	}
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("1 = 1").Delete(&model.RoutingRule{}).Error; err != nil {
			return err
		}
		for _, r := range rules {
			if err := tx.Create(r).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *RoutingRuleService) applyMergedRulesViaApi(rules []interface{}) (bool, error) {
	needRestart := false
	tags, err := s.loadDbRuleTags()
	if err != nil {
		return true, err
	}
	for _, tag := range tags {
		if err := s.xrayApi.DelRule(tag); err != nil {
			logger.Debug("Unable to delete routing rule by api:", err)
			needRestart = true
		}
	}
	for _, ruleObj := range rules {
		ruleJSON, err := json.Marshal(ruleObj)
		if err != nil {
			needRestart = true
			continue
		}
		if err := s.xrayApi.AddRule(ruleJSON, true); err != nil {
			logger.Debug("Unable to apply routing rule by api:", err)
			return true, err
		}
	}
	return needRestart, nil
}

func (s *RoutingRuleService) ReloadRoutingRules() (bool, error) {
	routingRuleMu.Lock()
	defer routingRuleMu.Unlock()
	return s.reloadRoutingRulesLocked()
}

func (s *RoutingRuleService) reloadRoutingRulesLocked() (bool, error) {
	rules, err := s.BuildDbRulesArray()
	if err != nil {
		return true, err
	}

	if p == nil || !p.IsRunning() {
		return false, nil
	}

	s.xrayApi.Init(p.GetAPIAddr())
	defer s.xrayApi.Close()

	needRestart, err := s.applyMergedRulesViaApi(rules)
	if err != nil {
		return true, err
	}
	return needRestart, nil
}
