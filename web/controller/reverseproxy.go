package controller

import (
	"errors"

	"github.com/alireza0/x-ui/web/service"

	"github.com/gin-gonic/gin"
)

var errReverseProxySiteIdRequired = errors.New("缺少站点 ID")

type ReverseProxyController struct {
	BaseController
}

type reverseProxySiteForm struct {
	Id              string `json:"id" form:"id"`
	Domain          string `json:"domain" form:"domain"`
	Kind            string `json:"kind" form:"kind"`
	Upstream        string `json:"upstream" form:"upstream"`
	Root            string `json:"root" form:"root"`
	Path            string `json:"path" form:"path"`
	StripPath       bool   `json:"stripPath" form:"stripPath"`
	Compress        bool   `json:"compress" form:"compress"`
	RequestHeaders  string `json:"requestHeaders" form:"requestHeaders"`
	ResponseHeaders string `json:"responseHeaders" form:"responseHeaders"`
	PreserveHost    bool   `json:"preserveHost" form:"preserveHost"`
	SkipVerify      bool   `json:"skipVerify" form:"skipVerify"`
	UpstreamHost    string `json:"upstreamHost" form:"upstreamHost"`
	Enabled         bool   `json:"enabled" form:"enabled"`
}

func (a *ReverseProxyController) initRouter(g *gin.RouterGroup) {
	api := g.Group("/reverseproxy")
	api.GET("/status", a.status)
	api.POST("/enable", a.enable)
	api.POST("/disable", a.disable)
	api.POST("/restart", a.restart)
	api.POST("/reload", a.reload)
	api.POST("/uninstall", a.uninstall)
	api.GET("/logs", a.logs)
	api.POST("/sites/add", a.addSite)
	api.POST("/sites/update", a.updateSite)
	api.POST("/sites/delete", a.deleteSite)
	api.POST("/sites/toggle", a.toggleSite)
}

func (a *ReverseProxyController) status(c *gin.Context) {
	status, err := service.GetReverseProxyStatus()
	jsonObj(c, status, err)
}

func (a *ReverseProxyController) enable(c *gin.Context) {
	st, err := service.StartReverseProxyEnable()
	jsonMsgObj(c, "网站反代启用任务已开始", st, err)
}

func (a *ReverseProxyController) disable(c *gin.Context) {
	st, err := service.StartReverseProxyDisable()
	jsonMsgObj(c, "网站反代停用任务已开始", st, err)
}

func (a *ReverseProxyController) restart(c *gin.Context) {
	err := service.RestartReverseProxyCaddy()
	jsonMsg(c, "重启 Caddy", err)
}

func (a *ReverseProxyController) reload(c *gin.Context) {
	err := service.ReloadReverseProxyCaddy()
	jsonMsg(c, "重载 Caddy 配置", err)
}

func (a *ReverseProxyController) uninstall(c *gin.Context) {
	err := service.UninstallReverseProxy()
	jsonMsg(c, "卸载 Caddy 组件", err)
}

func (a *ReverseProxyController) logs(c *gin.Context) {
	logs, err := service.CaddyLogs()
	jsonObj(c, gin.H{"logs": logs}, err)
}

func (a *ReverseProxyController) siteFromForm(form *reverseProxySiteForm) service.ReverseProxySite {
	return service.ReverseProxySite{
		Id:              form.Id,
		Domain:          form.Domain,
		Kind:            form.Kind,
		Upstream:        form.Upstream,
		Root:            form.Root,
		Path:            form.Path,
		StripPath:       form.StripPath,
		Compress:        form.Compress,
		RequestHeaders:  form.RequestHeaders,
		ResponseHeaders: form.ResponseHeaders,
		PreserveHost:    form.PreserveHost,
		SkipVerify:      form.SkipVerify,
		UpstreamHost:    form.UpstreamHost,
		Enabled:         form.Enabled,
	}
}

func (a *ReverseProxyController) addSite(c *gin.Context) {
	var form reverseProxySiteForm
	if err := c.ShouldBind(&form); err != nil {
		jsonObj(c, nil, err)
		return
	}
	st, err := service.AddReverseProxySite(a.siteFromForm(&form))
	jsonMsgObj(c, "添加站点", st, err)
}

func (a *ReverseProxyController) updateSite(c *gin.Context) {
	var form reverseProxySiteForm
	if err := c.ShouldBind(&form); err != nil {
		jsonObj(c, nil, err)
		return
	}
	if form.Id == "" {
		jsonObj(c, nil, errReverseProxySiteIdRequired)
		return
	}
	st, err := service.UpdateReverseProxySite(a.siteFromForm(&form))
	jsonMsgObj(c, "修改站点", st, err)
}

func (a *ReverseProxyController) deleteSite(c *gin.Context) {
	var form reverseProxySiteForm
	if err := c.ShouldBind(&form); err != nil {
		jsonObj(c, nil, err)
		return
	}
	if form.Id == "" {
		jsonObj(c, nil, errReverseProxySiteIdRequired)
		return
	}
	st, err := service.DeleteReverseProxySite(form.Id)
	jsonMsgObj(c, "删除站点", st, err)
}

func (a *ReverseProxyController) toggleSite(c *gin.Context) {
	var form reverseProxySiteForm
	if err := c.ShouldBind(&form); err != nil {
		jsonObj(c, nil, err)
		return
	}
	if form.Id == "" {
		jsonObj(c, nil, errReverseProxySiteIdRequired)
		return
	}
	st, err := service.ToggleReverseProxySite(form.Id, form.Enabled)
	jsonMsgObj(c, "更新站点状态", st, err)
}
