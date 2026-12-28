package controller

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/alireza0/x-ui/util/common"
	"github.com/alireza0/x-ui/web/service"

	"github.com/gin-gonic/gin"
)

type NodeSyncController struct {
	BaseController

	syncService service.NodeSyncService
}

type syncNodeForm struct {
	Remark    string `json:"remark" form:"remark"`
	Address   string `json:"address" form:"address"`
	Username  string `json:"username" form:"username"`
	Password  string `json:"password" form:"password"`
	Overwrite *bool  `json:"overwrite" form:"overwrite"`
}

func NewNodeSyncController(g *gin.RouterGroup) *NodeSyncController {
	a := &NodeSyncController{}
	a.initRouter(g)
	return a
}

func (a *NodeSyncController) initRouter(g *gin.RouterGroup) {
	g = g.Group("/node_sync")
	g.GET("/nodes", a.nodes)
	g.POST("/add", a.addNode)
	g.POST("/update/:id", a.updateNode)
	g.POST("/check/:id", a.checkNode)
	g.GET("/password/:id", a.nodePassword)
	g.POST("/delete/:id", a.deleteNode)
	g.POST("/move/:id", a.moveNode)
	g.POST("/sync", a.syncAll)
	g.POST("/sync/:id", a.syncNode)
	g.POST("/overwrite/:id", a.overwriteNode)
	g.POST("/auto", a.saveAuto)
	g.POST("/traffic-config", a.saveTrafficConfig)

	g.GET("/info", a.remoteInfo)
	g.GET("/export", a.exportData)
	g.POST("/receive-merge", a.receiveMerge)
	g.POST("/receive-traffic", a.receiveTraffic)
	g.POST("/receive-overwrite", a.receiveOverwrite)
	g.POST("/timezone/apply", a.applyTimezone)
	g.POST("/align-time/:id", a.alignTime)
	g.GET("/logs/:id", a.nodeLogs)

	// Legacy master/slave endpoints. They stay routed so old peers get a clear
	// message instead of silently overwriting data.
	g.POST("/init/:id", a.legacyEndpoint)
	g.POST("/push", a.syncAll)
	g.POST("/push/:id", a.syncNode)
	g.POST("/merge/:id", a.legacyEndpoint)
	g.POST("/receive-init", a.legacyEndpoint)
	g.POST("/receive-apply", a.legacyEndpoint)
	g.POST("/release", a.legacyEndpoint)
}

func (a *NodeSyncController) nodes(c *gin.Context) {
	info, err := a.syncService.PanelInfo()
	if err != nil {
		jsonObj(c, nil, err)
		return
	}
	nodes, err := a.syncService.ListNodes()
	if err != nil {
		jsonObj(c, nil, err)
		return
	}
	lineNodes, err := a.syncService.ListLineNodes()
	if err != nil {
		jsonObj(c, nil, err)
		return
	}
	autoInterval, _ := a.syncService.AutoInterval()
	trafficEnabled, trafficInterval, _ := a.syncService.TrafficSyncConfig()
	jsonObj(c, gin.H{
		"version":            info.Version,
		"panelId":            info.PanelId,
		"title":              info.Title,
		"selfAddress":        selfPanelAddress(c),
		"timezone":           info.Timezone,
		"zoneName":           info.ZoneName,
		"serverTime":         info.ServerTime,
		"autoInterval":       autoInterval,
		"trafficSyncEnabled": trafficEnabled,
		"trafficInterval":    trafficInterval,
		"nodes":              nodes,
		"lineNodes":          lineNodes,
	}, nil)
}

// recordSyncPanelAddress remembers the address peers actually used to reach
// this panel, so passive peers and the node directory can show it later.
func recordSyncPanelAddress(c *gin.Context) {
	address := selfPanelAddress(c)
	if address == "" {
		return
	}
	settingService := service.SettingService{}
	if current, err := settingService.GetSyncPanelAddress(); err == nil && current == address {
		return
	}
	_ = settingService.SetSyncPanelAddress(address)
}

func selfPanelAddress(c *gin.Context) string {
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	if proto := strings.ToLower(strings.TrimSpace(c.GetHeader("X-Forwarded-Proto"))); proto == "http" || proto == "https" {
		scheme = proto
	}
	basePath := ""
	if value, ok := c.Get("base_path"); ok {
		if path, ok := value.(string); ok {
			basePath = path
		}
	}
	return scheme + "://" + c.Request.Host + basePath
}

func (a *NodeSyncController) addNode(c *gin.Context) {
	var form syncNodeForm
	if err := c.ShouldBind(&form); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.added"), err)
		return
	}
	if isSelfPanelAddress(c, form.Address) {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.added"), common.NewError("不能添加本面板"))
		return
	}
	overwrite := form.Overwrite != nil && *form.Overwrite
	node, err := a.syncService.AddNode(form.Remark, form.Address, form.Username, form.Password, overwrite)
	jsonMsgObj(c, I18nWeb(c, "pages.nodeSync.toasts.added"), node, err)
}

func (a *NodeSyncController) updateNode(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.updated"), err)
		return
	}
	var form syncNodeForm
	if err := c.ShouldBind(&form); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.updated"), err)
		return
	}
	node, err := a.syncService.UpdateNode(id, form.Remark, form.Address, form.Username, form.Password, form.Overwrite)
	jsonMsgObj(c, I18nWeb(c, "pages.nodeSync.toasts.updated"), node, err)
}

func (a *NodeSyncController) nodePassword(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonObj(c, nil, err)
		return
	}
	password, err := a.syncService.GetNodePassword(id)
	if err != nil {
		jsonObj(c, nil, err)
		return
	}
	jsonObj(c, gin.H{"password": password}, nil)
}

func (a *NodeSyncController) checkNode(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonObj(c, nil, err)
		return
	}
	check, err := a.syncService.CheckNode(id)
	jsonObj(c, check, err)
}

func (a *NodeSyncController) deleteNode(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.deleted"), err)
		return
	}
	warning, err := a.syncService.DeleteNode(id)
	jsonMsgObj(c, I18nWeb(c, "pages.nodeSync.toasts.deleted"), warning, err)
}

func (a *NodeSyncController) moveNode(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.moved"), err)
		return
	}
	var form struct {
		Direction string `json:"direction" form:"direction"`
	}
	if err := c.ShouldBind(&form); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.moved"), err)
		return
	}
	err = a.syncService.MoveNode(id, strings.TrimSpace(form.Direction))
	jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.moved"), err)
}

func (a *NodeSyncController) syncNode(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.synced"), err)
		return
	}
	result, err := a.syncService.SyncNodes(id)
	jsonMsgObj(c, I18nWeb(c, "pages.nodeSync.toasts.synced"), result, err)
}

func (a *NodeSyncController) syncAll(c *gin.Context) {
	result, err := a.syncService.SyncNodes(0)
	jsonMsgObj(c, I18nWeb(c, "pages.nodeSync.toasts.synced"), result, err)
}

func (a *NodeSyncController) overwriteNode(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.overwritten"), err)
		return
	}
	result, err := a.syncService.OverwriteNode(id)
	jsonMsgObj(c, I18nWeb(c, "pages.nodeSync.toasts.overwritten"), result, err)
}

type syncAutoForm struct {
	Interval *int `json:"interval" form:"interval"`
}

func (a *NodeSyncController) saveAuto(c *gin.Context) {
	var form syncAutoForm
	if err := c.ShouldBind(&form); err != nil || form.Interval == nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.autoSync"), common.NewError("自动同步频率无效"))
		return
	}
	if err := a.syncService.SetAutoSync(*form.Interval); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.autoSync"), err)
		return
	}
	jsonObj(c, gin.H{"interval": *form.Interval}, nil)
}

type syncTrafficConfigForm struct {
	Enabled  *bool `json:"enabled" form:"enabled"`
	Interval *int  `json:"interval" form:"interval"`
}

func (a *NodeSyncController) saveTrafficConfig(c *gin.Context) {
	var form syncTrafficConfigForm
	if err := c.ShouldBind(&form); err != nil || form.Enabled == nil || form.Interval == nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.trafficSync"), common.NewError("流量同步配置无效"))
		return
	}
	if err := a.syncService.SetTrafficSyncConfig(*form.Enabled, *form.Interval); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.trafficSync"), err)
		return
	}
	jsonObj(c, gin.H{"enabled": *form.Enabled, "interval": *form.Interval}, nil)
}

func (a *NodeSyncController) receiveTraffic(c *gin.Context) {
	recordSyncPanelAddress(c)
	payload := &service.SyncTrafficPayload{}
	if err := c.ShouldBindJSON(payload); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.trafficSync"), err)
		return
	}
	result, err := a.syncService.ReceiveTraffic(payload)
	jsonObj(c, result, err)
}

func (a *NodeSyncController) remoteInfo(c *gin.Context) {
	recordSyncPanelAddress(c)
	info, err := a.syncService.PanelInfo()
	jsonObj(c, info, err)
}

func (a *NodeSyncController) exportData(c *gin.Context) {
	recordSyncPanelAddress(c)
	payload, err := a.syncService.BuildExportPayload()
	jsonObj(c, payload, err)
}

func (a *NodeSyncController) receiveMerge(c *gin.Context) {
	recordSyncPanelAddress(c)
	payload := &service.SyncPayload{}
	if err := c.ShouldBindJSON(payload); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.synced"), err)
		return
	}
	result, err := a.syncService.ReceiveMerge(payload)
	jsonObj(c, result, err)
}

func (a *NodeSyncController) receiveOverwrite(c *gin.Context) {
	recordSyncPanelAddress(c)
	payload := &service.SyncPayload{}
	if err := c.ShouldBindJSON(payload); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.synced"), err)
		return
	}
	result, err := a.syncService.ReceiveOverwrite(payload)
	jsonObj(c, result, err)
}

type syncTimezoneForm struct {
	Timezone  string `json:"timezone" form:"timezone"`
	UtcOffset *int64 `json:"utcOffset" form:"utcOffset"`
}

func (a *NodeSyncController) applyTimezone(c *gin.Context) {
	recordSyncPanelAddress(c)
	var form syncTimezoneForm
	if err := c.ShouldBind(&form); err != nil {
		jsonObj(c, nil, err)
		return
	}
	info, err := a.syncService.ApplyTimezone(form.Timezone, form.UtcOffset)
	jsonObj(c, info, err)
}

func (a *NodeSyncController) alignTime(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonObj(c, nil, err)
		return
	}
	result, err := a.syncService.AlignNodeTimezone(id)
	jsonObj(c, result, err)
}

func (a *NodeSyncController) nodeLogs(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonObj(c, nil, err)
		return
	}
	logs, err := a.syncService.ListLogs(id)
	jsonObj(c, gin.H{"logs": logs}, err)
}

func (a *NodeSyncController) legacyEndpoint(c *gin.Context) {
	jsonMsg(c, I18nWeb(c, "pages.nodeSync.toasts.synced"),
		common.NewError("节点同步已改为对等双向同步，请把两端面板都升级到新版"))
}

func isSelfPanelAddress(c *gin.Context, address string) bool {
	address = strings.TrimSpace(address)
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" {
		return false
	}
	return strings.EqualFold(parsed.Host, c.Request.Host)
}
