package controller

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/alireza0/x-ui/database/model"

	"github.com/gin-gonic/gin"
)

type ruleForm struct {
	Tag     string          `json:"tag" form:"tag"`
	RawJson string          `json:"rawJson" form:"rawJson"`
	Rule    json.RawMessage `json:"rule"`
	Index   *int            `json:"index" form:"index"`
}

func (f *ruleForm) toModel() (*model.RoutingRule, int, error) {
	raw := strings.TrimSpace(f.RawJson)
	if len(f.Rule) > 0 && string(f.Rule) != "null" {
		raw = string(f.Rule)
	}
	if raw == "" {
		return nil, -1, errors.New("rule or rawJson is required")
	}
	var obj map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return nil, -1, err
	}
	tag := strings.TrimSpace(f.Tag)
	if tag == "" {
		tag, _ = obj["ruleTag"].(string)
	}
	delete(obj, "ruleTag")
	normalized, _ := json.Marshal(obj)
	index := -1
	if f.Index != nil {
		index = *f.Index
	}
	return &model.RoutingRule{Tag: tag, RawJson: string(normalized)}, index, nil
}

func (a *APIController) getRuleByTag(c *gin.Context) {
	rule, err := a.routingRuleController.routingRuleService.GetRuleByTag(c.Param("tag"))
	jsonObj(c, rule, err)
}

func (a *APIController) addRule(c *gin.Context) {
	form := ruleForm{}
	if err := c.ShouldBind(&form); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.routingRules.update"), err)
		return
	}
	rule, index, err := form.toModel()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.routingRules.update"), err)
		return
	}
	rule, needRestart, err := a.routingRuleController.routingRuleService.AddRule(rule, index)
	jsonMsgObj(c, I18nWeb(c, "pages.routingRules.update"), rule, err)
	if err == nil && needRestart {
		a.routingRuleController.xrayService.SetToNeedRestart()
	}
}

func (a *APIController) updateRule(c *gin.Context) {
	form := ruleForm{}
	if err := c.ShouldBind(&form); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.routingRules.update"), err)
		return
	}
	rule, index, err := form.toModel()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.routingRules.update"), err)
		return
	}
	rule, needRestart, err := a.routingRuleController.routingRuleService.UpdateRule(c.Param("tag"), rule, index)
	jsonMsgObj(c, I18nWeb(c, "pages.routingRules.update"), rule, err)
	if err == nil && needRestart {
		a.routingRuleController.xrayService.SetToNeedRestart()
	}
}

func (a *APIController) delRule(c *gin.Context) {
	needRestart, err := a.routingRuleController.routingRuleService.DelRule(c.Param("tag"))
	jsonMsg(c, I18nWeb(c, "pages.routingRules.update"), err)
	if err == nil && needRestart {
		a.routingRuleController.xrayService.SetToNeedRestart()
	}
}

func (a *APIController) getInboundByTag(c *gin.Context) {
	inbound, err := a.inboundController.inboundService.GetInboundByTag(c.Param("tag"))
	jsonObj(c, inbound, err)
}

func (a *APIController) getInboundsByPort(c *gin.Context) {
	port, err := strconv.Atoi(c.Param("port"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.obtain"), err)
		return
	}
	inbounds, err := a.inboundController.inboundService.GetInboundsByPort(port)
	jsonObj(c, inbounds, err)
}

func (a *APIController) delInboundByTag(c *gin.Context) {
	id, needRestart, err := a.inboundController.inboundService.DelInboundByTag(c.Param("tag"))
	jsonMsgObj(c, I18nWeb(c, "delete"), id, err)
	if err == nil && needRestart {
		a.inboundController.xrayService.SetToNeedRestart()
	}
}

func (a *APIController) delInboundsByPort(c *gin.Context) {
	port, err := strconv.Atoi(c.Param("port"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "delete"), err)
		return
	}
	ids, needRestart, err := a.inboundController.inboundService.DelInboundsByPort(port)
	jsonMsgObj(c, I18nWeb(c, "delete"), ids, err)
	if needRestart {
		a.inboundController.xrayService.SetToNeedRestart()
	}
}

func (a *APIController) getOutboundByTag(c *gin.Context) {
	outbound, err := a.outboundController.outboundService.GetOutboundByTag(c.Param("tag"))
	jsonObj(c, outbound, err)
}

func (a *APIController) delOutboundByTag(c *gin.Context) {
	id, needRestart, err := a.outboundController.outboundService.DelOutboundByTag(c.Param("tag"))
	jsonMsgObj(c, I18nWeb(c, "pages.outbounds.delete"), id, err)
	if err == nil && needRestart {
		a.outboundController.xrayService.SetToNeedRestart()
	}
}
