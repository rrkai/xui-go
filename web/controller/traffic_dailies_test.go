package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alireza0/x-ui/database"
	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/web/locale"
	"github.com/alireza0/x-ui/web/session"
	"github.com/alireza0/x-ui/xray"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	trafficDailiesTestToken = "placeholder-api-token-for-tests"
	trafficDailiesTestEmail = "secret-client@example.com"
)

type trafficDailiesResponse struct {
	Success bool            `json:"success"`
	Msg     string          `json:"msg"`
	Obj     json.RawMessage `json:"obj"`
}

type trafficDailiesObject struct {
	Timezone string                   `json:"timezone"`
	From     string                   `json:"from"`
	To       string                   `json:"to"`
	Days     int                      `json:"days"`
	Rows     []map[string]interface{} `json:"rows"`
}

func newTrafficDailiesTestRouter(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	if err := database.InitDB(filepath.Join(t.TempDir(), "x-ui.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDB() })
	db := database.GetDB()

	engine := gin.New()
	store := cookie.NewStore([]byte("traffic-dailies-test-secret"))
	engine.Use(sessions.Sessions("x-ui", store))
	engine.Use(func(c *gin.Context) {
		c.Set("I18n", func(locale.I18nType, string, ...string) string { return "" })
	})
	engine.POST("/test-login", func(c *gin.Context) {
		if err := session.SetLoginUser(c, &model.User{Id: 1, Username: "admin", Password: "admin"}); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "msg": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	NewAPIController(engine.Group("/"), &ServerController{})
	return engine, db
}

func createControllerTrafficInbounds(t *testing.T, db *gorm.DB, ids ...int) {
	t.Helper()
	for _, id := range ids {
		inbound := &model.Inbound{
			Id:             id,
			Tag:            fmt.Sprintf("controller-traffic-in-%d", id),
			Port:           30000 + id,
			Protocol:       model.VLESS,
			Settings:       `{"clients":[]}`,
			StreamSettings: "{}",
			Enable:         true,
		}
		if err := db.Create(inbound).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func setControllerSetting(t *testing.T, db *gorm.DB, key string, value string) {
	t.Helper()
	if err := db.Where("key = ?", key).Delete(&model.Setting{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Setting{Key: key, Value: value}).Error; err != nil {
		t.Fatal(err)
	}
}

func decodeTrafficDailiesResponse(t *testing.T, recorder *httptest.ResponseRecorder) trafficDailiesResponse {
	t.Helper()
	var resp trafficDailiesResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response %q: %v", recorder.Body.String(), err)
	}
	return resp
}

func getTrafficDailiesWithBearer(t *testing.T, engine *gin.Engine, query string, token string) *httptest.ResponseRecorder {
	t.Helper()
	path := "/xui/API/server/trafficDailies"
	if query != "" {
		path += "?" + query
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	return recorder
}

func TestTrafficDailiesDaysParameter(t *testing.T) {
	engine, db := newTrafficDailiesTestRouter(t)
	setControllerSetting(t, db, "timeLocation", "Asia/Hong_Kong")
	setControllerSetting(t, db, "apiEnable", "true")
	setControllerSetting(t, db, "apiToken", trafficDailiesTestToken)

	location, err := time.LoadLocation("Asia/Hong_Kong")
	if err != nil {
		t.Fatal(err)
	}
	today := time.Now().In(location).Format("2006-01-02")
	todayDate, err := time.Parse("2006-01-02", today)
	if err != nil {
		t.Fatal(err)
	}
	yesterday := todayDate.AddDate(0, 0, -1).Format("2006-01-02")

	cases := []struct {
		query string
		days  int
	}{
		{"", 90},
		{"days=1", 1},
		{"days=90", 90},
		{"days=100", 100},
	}
	for _, tc := range cases {
		recorder := getTrafficDailiesWithBearer(t, engine, tc.query, trafficDailiesTestToken)
		if recorder.Code != http.StatusOK {
			t.Fatalf("query %q status = %d, body=%s", tc.query, recorder.Code, recorder.Body.String())
		}
		resp := decodeTrafficDailiesResponse(t, recorder)
		if !resp.Success {
			t.Fatalf("query %q failed: %+v", tc.query, resp)
		}
		var obj trafficDailiesObject
		if err := json.Unmarshal(resp.Obj, &obj); err != nil {
			t.Fatalf("query %q decode obj: %v", tc.query, err)
		}
		if obj.Timezone != "Asia/Hong_Kong" || obj.Days != tc.days || obj.To != yesterday {
			t.Fatalf("query %q metadata = %+v, want days=%d to=%s", tc.query, obj, tc.days, yesterday)
		}
		wantFrom := todayDate.AddDate(0, 0, -tc.days).Format("2006-01-02")
		if obj.From != wantFrom {
			t.Fatalf("query %q from = %s, want %s", tc.query, obj.From, wantFrom)
		}
		if obj.Rows == nil || len(obj.Rows) != 0 {
			t.Fatalf("query %q rows should be empty: %+v", tc.query, obj.Rows)
		}
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal(resp.Obj, &envelope); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"timezone", "from", "to", "days", "rows"} {
			if _, ok := envelope[key]; !ok {
				t.Fatalf("query %q missing obj field %s", tc.query, key)
			}
		}
		if len(envelope) != 5 {
			t.Fatalf("query %q unexpected obj fields: %v", tc.query, envelope)
		}
	}

	for _, query := range []string{"days=0", "days=-1", "days=101", "days=abc", "days=1.5", "days="} {
		recorder := getTrafficDailiesWithBearer(t, engine, query, trafficDailiesTestToken)
		if recorder.Code != http.StatusOK {
			t.Fatalf("query %q status = %d, body=%s", query, recorder.Code, recorder.Body.String())
		}
		resp := decodeTrafficDailiesResponse(t, recorder)
		if resp.Success || resp.Msg == "" || !strings.Contains(strings.ToLower(resp.Msg), "days") {
			t.Fatalf("query %q should fail with clear days message: %+v", query, resp)
		}
		if string(resp.Obj) != "null" {
			t.Fatalf("query %q failed response obj should be null: %s", query, resp.Obj)
		}
	}
}

func TestTrafficDailiesAggregatesEmailsAndExcludesToday(t *testing.T) {
	engine, db := newTrafficDailiesTestRouter(t)
	setControllerSetting(t, db, "timeLocation", "Asia/Hong_Kong")
	setControllerSetting(t, db, "apiEnable", "true")
	setControllerSetting(t, db, "apiToken", trafficDailiesTestToken)

	location, err := time.LoadLocation("Asia/Hong_Kong")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(location)
	today := now.Format("2006-01-02")
	yesterday := now.AddDate(0, 0, -1).Format("2006-01-02")
	createControllerTrafficInbounds(t, db, 5383, 42)
	if err := db.Create(&[]xray.ClientTraffic{
		{InboundId: 5383, Email: trafficDailiesTestEmail, Enable: true},
		{InboundId: 5383, Email: "second-client@example.com", Enable: true},
		{InboundId: 42, Email: "third-client@example.com", Enable: true},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&[]model.ClientTrafficDaily{
		{Email: trafficDailiesTestEmail, Day: yesterday, Up: 43992325305, Down: 2895184504},
		{Email: "second-client@example.com", Day: yesterday, Up: 100, Down: 50},
		{Email: "third-client@example.com", Day: yesterday, Up: 7, Down: 8},
		{Email: trafficDailiesTestEmail, Day: today, Up: 999999, Down: 999999},
	}).Error; err != nil {
		t.Fatal(err)
	}

	recorder := getTrafficDailiesWithBearer(t, engine, "days=1", trafficDailiesTestToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	for _, sensitive := range []string{trafficDailiesTestEmail, "second-client@example.com", "third-client@example.com", trafficDailiesTestToken, "password", "SQLite format 3"} {
		if strings.Contains(body, sensitive) {
			t.Fatalf("response leaks %q: %s", sensitive, body)
		}
	}
	resp := decodeTrafficDailiesResponse(t, recorder)
	if !resp.Success {
		t.Fatalf("request failed: %+v", resp)
	}
	var rawObj struct {
		Timezone string            `json:"timezone"`
		From     string            `json:"from"`
		To       string            `json:"to"`
		Days     int               `json:"days"`
		Rows     []json.RawMessage `json:"rows"`
	}
	if err := json.Unmarshal(resp.Obj, &rawObj); err != nil {
		t.Fatal(err)
	}
	if rawObj.From != yesterday || rawObj.To != yesterday || rawObj.Days != 1 || len(rawObj.Rows) != 2 {
		t.Fatalf("unexpected obj: %s", resp.Obj)
	}
	var rows []map[string]interface{}
	if err := json.Unmarshal(resp.Obj, &struct {
		Rows *[]map[string]interface{} `json:"rows"`
	}{Rows: &rows}); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	wantKeys := map[string]bool{"inbound_id": true, "day": true, "up": true, "down": true}
	for _, row := range rows {
		if len(row) != len(wantKeys) {
			t.Fatalf("row has unexpected fields: %+v", row)
		}
		for key := range row {
			if !wantKeys[key] {
				t.Fatalf("row has unexpected field %q: %+v", key, row)
			}
		}
	}
	if rows[0]["inbound_id"].(float64) != 42 || rows[0]["day"].(string) != yesterday || rows[0]["up"].(float64) != 7 || rows[0]["down"].(float64) != 8 {
		t.Fatalf("unexpected first row: %+v", rows[0])
	}
	if rows[1]["inbound_id"].(float64) != 5383 || rows[1]["day"].(string) != yesterday ||
		rows[1]["up"].(float64) != float64(43992325305+100) || rows[1]["down"].(float64) != float64(2895184504+50) {
		t.Fatalf("same-inbound rows were not summed: %+v", rows[1])
	}
}

func TestTrafficDailiesAuthAndNoSensitiveOutput(t *testing.T) {
	engine, db := newTrafficDailiesTestRouter(t)
	setControllerSetting(t, db, "timeLocation", "Asia/Hong_Kong")
	setControllerSetting(t, db, "apiEnable", "true")
	setControllerSetting(t, db, "apiToken", trafficDailiesTestToken)
	location, err := time.LoadLocation("Asia/Hong_Kong")
	if err != nil {
		t.Fatal(err)
	}
	yesterday := time.Now().In(location).AddDate(0, 0, -1).Format("2006-01-02")
	createControllerTrafficInbounds(t, db, 7)
	if err := db.Create(&xray.ClientTraffic{InboundId: 7, Email: trafficDailiesTestEmail, Enable: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ClientTrafficDaily{Email: trafficDailiesTestEmail, Day: yesterday, Up: 11, Down: 22}).Error; err != nil {
		t.Fatal(err)
	}

	// Unauthenticated AJAX request is rejected with 401.
	req := httptest.NewRequest(http.MethodGet, "/xui/API/server/trafficDailies?days=1", nil)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	if resp := decodeTrafficDailiesResponse(t, recorder); resp.Success {
		t.Fatalf("unauthenticated request must fail: %+v", resp)
	}

	// Unauthenticated non-AJAX request follows the existing redirect behavior.
	req = httptest.NewRequest(http.MethodGet, "/xui/API/server/trafficDailies", nil)
	recorder = httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusTemporaryRedirect {
		t.Fatalf("non-AJAX unauthenticated status = %d, want redirect", recorder.Code)
	}

	// Invalid token is rejected.
	recorder = getTrafficDailiesWithBearer(t, engine, "days=1", "wrong-token")
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	if resp := decodeTrafficDailiesResponse(t, recorder); resp.Success {
		t.Fatalf("wrong token must fail: %+v", resp)
	}

	// Valid Bearer token succeeds.
	recorder = getTrafficDailiesWithBearer(t, engine, "days=1", trafficDailiesTestToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("bearer status = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	resp := decodeTrafficDailiesResponse(t, recorder)
	if !resp.Success {
		t.Fatalf("bearer request failed: %+v", resp)
	}
	body := recorder.Body.String()
	for _, sensitive := range []string{trafficDailiesTestEmail, trafficDailiesTestToken, "password", "SQLite format 3"} {
		if strings.Contains(body, sensitive) {
			t.Fatalf("bearer response leaks %q: %s", sensitive, body)
		}
	}

	// Existing login session cookie works without Bearer.
	loginReq := httptest.NewRequest(http.MethodPost, "/test-login", nil)
	loginRecorder := httptest.NewRecorder()
	engine.ServeHTTP(loginRecorder, loginReq)
	if loginRecorder.Code != http.StatusOK {
		t.Fatalf("test login status = %d, body=%s", loginRecorder.Code, loginRecorder.Body.String())
	}
	cookies := loginRecorder.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("test login did not set a session cookie")
	}
	sessionReq := httptest.NewRequest(http.MethodGet, "/xui/API/server/trafficDailies?days=1", nil)
	for _, cookie := range cookies {
		sessionReq.AddCookie(cookie)
	}
	sessionRecorder := httptest.NewRecorder()
	engine.ServeHTTP(sessionRecorder, sessionReq)
	if sessionRecorder.Code != http.StatusOK {
		t.Fatalf("session status = %d, body=%s", sessionRecorder.Code, sessionRecorder.Body.String())
	}
	sessionResp := decodeTrafficDailiesResponse(t, sessionRecorder)
	if !sessionResp.Success {
		t.Fatalf("session request failed: %+v", sessionResp)
	}
	var sessionObj trafficDailiesObject
	if err := json.Unmarshal(sessionResp.Obj, &sessionObj); err != nil {
		t.Fatal(err)
	}
	if len(sessionObj.Rows) != 1 || sessionObj.Rows[0]["up"].(float64) != 11 || sessionObj.Rows[0]["down"].(float64) != 22 {
		t.Fatalf("unexpected session rows: %+v", sessionObj.Rows)
	}
	sessionBody := sessionRecorder.Body.String()
	for _, sensitive := range []string{trafficDailiesTestEmail, trafficDailiesTestToken, "password", "SQLite format 3"} {
		if strings.Contains(sessionBody, sensitive) {
			t.Fatalf("session response leaks %q: %s", sensitive, sessionBody)
		}
	}
}

func TestTrafficDailiesQueryFailureResponse(t *testing.T) {
	engine, db := newTrafficDailiesTestRouter(t)
	setControllerSetting(t, db, "timeLocation", "UTC")
	setControllerSetting(t, db, "apiEnable", "true")
	setControllerSetting(t, db, "apiToken", trafficDailiesTestToken)
	if err := db.Migrator().DropTable(&model.ClientTrafficDaily{}); err != nil {
		t.Fatal(err)
	}
	recorder := getTrafficDailiesWithBearer(t, engine, "days=1", trafficDailiesTestToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	resp := decodeTrafficDailiesResponse(t, recorder)
	if resp.Success || string(resp.Obj) != "null" || resp.Msg == "" {
		t.Fatalf("query failure should return success:false with no obj: %+v", resp)
	}
}
