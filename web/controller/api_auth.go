package controller

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/alireza0/x-ui/logger"
	"github.com/alireza0/x-ui/web/service"
	"github.com/alireza0/x-ui/web/session"

	"github.com/gin-gonic/gin"
)

// checkApiAuth accepts either the panel login cookie or "Authorization: Bearer <token>"
// when API token access is enabled in the panel settings.
func (a *APIController) checkApiAuth(c *gin.Context) {
	auth := strings.TrimSpace(c.GetHeader("Authorization"))
	if len(auth) < 7 || !strings.EqualFold(auth[:7], "Bearer ") {
		a.checkLogin(c)
		return
	}
	given := strings.TrimSpace(auth[7:])

	settingService := service.SettingService{}
	token, err := settingService.GetApiToken()
	if err != nil {
		logger.Warning("read API token failed:", err)
	}
	if token == "" || given == "" || subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
		logger.Warning("API token rejected, ip:", getRemoteIp(c))
		pureJsonMsg(c, http.StatusUnauthorized, false, "invalid or disabled API token")
		c.Abort()
		return
	}

	userService := service.UserService{}
	user, err := userService.GetFirstUser()
	if err != nil {
		pureJsonMsg(c, http.StatusInternalServerError, false, err.Error())
		c.Abort()
		return
	}
	session.SetApiUser(c, user)
	c.Next()
}
