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
	ruleJSONs, err := s.validateRules(rules)
	if err != nil {
		return false, err
	}

	routingRuleMu.Lock()
	defer routingRuleMu.Unlock()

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

func (s *RoutingRuleService) ReplaceBalancerTag(oldTag, newTag string) error {
	routingRuleMu.Lock()
	defer routingRuleMu.Unlock()
	rules, err := s.GetAllRules()
	if err != nil {
		return err
	}
	db := database.GetDB()
	changed := false
	for _, r := range rules {
		var raw map[string]interface{}
		if json.Unmarshal([]byte(r.RawJson), &raw) != nil {
			continue
		}
		bt, _ := raw["balancerTag"].(string)
		if bt != oldTag {
			continue
		}
		raw["balancerTag"] = newTag
		newRaw, _ := json.Marshal(raw)
		r.RawJson = string(newRaw)
		if err := db.Save(r).Error; err != nil {
			return err
		}
		(&SyncStateService{}).Touch(SyncKindRule, r.Tag, false)
		changed = true
	}
	if !changed {
		return nil
	}
	needRestart, err := s.reloadRoutingRulesLocked()
	if err != nil {
		return err
	}
	if needRestart {
		isNeedXrayRestart.Store(true)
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
