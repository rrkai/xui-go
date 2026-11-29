package web

import (
	"context"
	"embed"
	"html/template"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/alireza0/x-ui/config"
	"github.com/alireza0/x-ui/iplimit"
	"github.com/alireza0/x-ui/logger"
	"github.com/alireza0/x-ui/util/common"
	"github.com/alireza0/x-ui/util/cronspec"
	"github.com/alireza0/x-ui/web/controller"
	"github.com/alireza0/x-ui/web/job"
	"github.com/alireza0/x-ui/web/locale"
	"github.com/alireza0/x-ui/web/middleware"
	"github.com/alireza0/x-ui/web/network"
	"github.com/alireza0/x-ui/web/service"

	"github.com/gin-contrib/gzip"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/robfig/cron/v3"
)

//go:embed assets/*
var assetsFS embed.FS

//go:embed html/*
var htmlFS embed.FS

//go:embed translation/*
var i18nFS embed.FS

var startTime = time.Now()

type Server struct {
	httpServer  *http.Server
	listener    net.Listener
	certManager *network.CertManager

	index  *controller.IndexController
	server *controller.ServerController
	xui    *controller.XUIController
	api    *controller.APIController

	ipLimitFw      iplimit.Firewall
	xrayService    service.XrayService
	settingService service.SettingService
	tgbotService   service.Tgbot

	cron *cron.Cron

	ctx    context.Context
	cancel context.CancelFunc
}

func NewServer() *Server {
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{
		ctx:    ctx,
		cancel: cancel,
	}
}

func (s *Server) getHtmlFiles() ([]string, error) {
	files := make([]string, 0)
	dir, _ := os.Getwd()
	err := fs.WalkDir(os.DirFS(dir), "web/html", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

func (s *Server) getHtmlTemplate(funcMap template.FuncMap) (*template.Template, error) {
	t := template.New("").Funcs(funcMap)
	err := fs.WalkDir(htmlFS, "html", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			newT, err := t.ParseFS(htmlFS, path+"/*.html")
			if err != nil {
				// ignore
				return nil
			}
			t = newT
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (s *Server) initRouter() (*gin.Engine, error) {
	if config.IsDebug() {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.DefaultWriter = io.Discard
		gin.DefaultErrorWriter = io.Discard
		gin.SetMode(gin.ReleaseMode)
	}

	engine := gin.Default()

	webDomain, err := s.settingService.GetWebDomain()
	if err != nil {
		return nil, err
	}

	if webDomain != "" {
		engine.Use(middleware.DomainValidatorMiddleware(webDomain))
	}

	secret, err := s.settingService.GetSecret()
	if err != nil {
		return nil, err
	}

	basePath, err := s.settingService.GetBasePath()
	if err != nil {
		return nil, err
	}

	sessionMaxAge, err := s.settingService.GetSessionMaxAge()
	if err != nil {
		return nil, err
	}
	// Assets are served pre-compressed by serveAssets, so exclude them from the
	// on-the-fly gzip middleware to avoid recompressing them on every request.
	// Keep the default minimum length: gin-contrib/gzip drops buffered writes
	// smaller than a non-zero threshold when a later write crosses it, which
	// truncates HTML (for example, the login page's head) for gzip clients.
	// The raw database download must stay uncompressed so it is saved as a
	// valid SQLite file.
	engine.Use(gzip.Gzip(gzip.DefaultCompression,
		gzip.WithExcludedPaths([]string{basePath + "xui/API/server/getDb", basePath + "assets/"})))
	assetsBasePath := basePath + "assets/"

	store := cookie.NewStore(secret)
	sessionOptions := sessions.Options{
		Path:     basePath,
		HttpOnly: true,
	}
	if sessionMaxAge > 0 {
		sessionOptions.MaxAge = sessionMaxAge * 60
	}
	store.Options(sessionOptions)
	engine.Use(sessions.Sessions("x-ui", store))
	iplimitSupported := "true"
	if !s.ipLimitFw.Supported() {
		iplimitSupported = "false"
	}
	engine.Use(func(c *gin.Context) {
		c.Set("base_path", basePath)
		c.Set("iplimitSupported", iplimitSupported)
	})
	engine.Use(func(c *gin.Context) {
		uri := c.Request.RequestURI
		if strings.HasPrefix(uri, assetsBasePath) {
			c.Header("Cache-Control", "max-age=31536000")
		}
	})

	// init i18n
	err = locale.InitLocalizer(i18nFS, &s.settingService)
	if err != nil {
		return nil, err
	}

	// Apply locale middleware for i18n
	i18nWebFunc := func(key string, params ...string) string {
		return locale.I18n(locale.Web, key, params...)
	}
	engine.FuncMap["i18n"] = i18nWebFunc
	engine.Use(locale.LocalizerMiddleware())

	// set static files and template
	if config.IsDebug() {
		// for development
		files, err := s.getHtmlFiles()
		if err != nil {
			return nil, err
		}
		engine.LoadHTMLFiles(files...)
	} else {
		// for production
		template, err := s.getHtmlTemplate(engine.FuncMap)
		if err != nil {
			return nil, err
		}
		engine.SetHTMLTemplate(template)
	}
	engine.GET(basePath+"assets/*filepath", serveAssets)
	engine.GET("/favicon.ico", func(c *gin.Context) {
		c.Redirect(http.StatusMovedPermanently, assetsBasePath+"img/favicon.ico")
	})

	g := engine.Group(basePath)

	s.index = controller.NewIndexController(g)
	s.server = controller.NewServerController(g)
	s.xui = controller.NewXUIController(g)
	s.api = controller.NewAPIController(g, s.server)

	engine.NoRoute(func(c *gin.Context) {
		c.AbortWithStatus(http.StatusNotFound)
	})

	return engine, nil
}

func (s *Server) startTask(ipLimitCron bool) {
	err := s.xrayService.RestartXray(true)
	if err != nil {
		logger.Warning("start xray failed:", err)
	}
	// Check whether xray is running every 30 seconds
	s.cron.AddJob("@every 30s", job.NewCheckXrayRunningJob())

	// Process ip online and ip limit
	s.cron.AddJob("@every 2s", job.NewIpLimitJob())

	// Check if xray needs to be restarted
	s.cron.AddFunc("@every 10s", func() {
		if s.xrayService.IsNeedRestartAndSetFalse() {
			err := s.xrayService.RestartXray(false)
			if err != nil {
				logger.Error("restart xray failed:", err)
			}
		}
	})

	go func() {
		time.Sleep(time.Second * 5)
		// Statistics every 10 seconds, start the delay for 5 seconds for the first time, and staggered with the time to restart xray
		s.cron.AddJob("@every 10s", job.NewXrayTrafficJob())
	}()

	// Prune daily traffic buckets older than 90 days on the 1st of each month at 05:00
	s.cron.AddJob("0 0 5 1 * *", job.NewClientTrafficDailyCleanupJob())

	s.cron.AddJob("@every 1m", job.NewAutoBackupJob())

	// Keep per-inbound nftables rate limits in sync with the database.
	s.cron.AddJob("@every 30s", job.NewRateLimitJob())
	if err := (&service.RateLimitService{}).Reconcile(); err != nil {
		logger.Warning("initial rate limit reconcile failed:", err)
	}

	// Push master data to ready slave panels on the configured interval.
	s.cron.AddJob("@every 30s", job.NewNodeSyncAutoJob())

	// Make a traffic condition every day, 8:30
	var entry cron.EntryID
	isTgbotenabled, err := s.settingService.GetTgbotenabled()
	if (err == nil) && (isTgbotenabled) {
		runtime, err := s.settingService.GetTgbotRuntime()
		if err != nil || runtime == "" {
			logger.Errorf("Add NewStatsNotifyJob error[%s], Runtime[%s] invalid, will run default", err, runtime)
			runtime = "@daily"
		}
		logger.Infof("Tg notify enabled,run at %s", runtime)
		// The scheduler requires a seconds field, so parse the admin-supplied
		// schedule here to accept standard five-field crontab too.
		schedule, err := cronspec.Parse(runtime)
		if err != nil {
			logger.Warning("Add NewStatsNotifyJob error, will run default:", err)
			schedule, _ = cronspec.Parse("@daily")
		}
		if schedule != nil {
			s.cron.Schedule(schedule, job.NewStatsNotifyJob())
		}

		// Check CPU load and alarm to TgBot if threshold passes
		cpuThreshold, err := s.settingService.GetTgCpu()
		if (err == nil) && (cpuThreshold > 0) {
			s.cron.AddJob("@every 10s", job.NewCheckCpuJob())
		}
	} else {
		s.cron.Remove(entry)
	}
}

func (s *Server) Start() (err error) {
	// This is an anonymous function, no function name
	defer func() {
		if err != nil {
			s.Stop()
		}
	}()

	service.MigrateLegacyXuiGoDir()

	// A database restored from another panel carries that panel's identity.
	// Compare the recorded host fingerprint before any peer can use it.
	if err := (&service.SettingService{}).EnsurePanelIdentity(); err != nil {
		logger.Warning("check panel identity failed:", err)
	}

	// The title lives in panel.json so a restored database cannot rename this
	// panel. Seed the file once from the legacy database setting.
	if err := (&service.SettingService{}).EnsurePanelTitleFile(); err != nil {
		logger.Warning("prepare panel title file failed:", err)
	}

	// If the panel crashed while port 80 was temporarily freed for a
	// certificate request, bring the stopped service back up.
	go service.RecoverPort80Release()

	loc, err := s.settingService.GetTimeLocation()
	if err != nil {
		return err
	}
	// Day buckets and user-facing timestamps follow the panel time zone, not
	// the host TZ, which is usually UTC on VPS images.
	time.Local = loc

	s.ipLimitFw = iplimit.NewFirewall()
	if s.ipLimitFw.Supported() {
		if err := s.ipLimitFw.Init(); err != nil {
			logger.Error("init iplimit failed:", err)
		}
	}

	ipBlockAfterRemove, _ := s.settingService.GetIpBlockAfterRemove()
	if err := service.InitOnlineStore(s.ipLimitFw, ipBlockAfterRemove); err != nil {
		logger.Warning("init online store failed:", err)
	}

	s.cron = cron.New(cron.WithLocation(loc), cron.WithSeconds())
	s.cron.Start()

	engine, err := s.initRouter()
	if err != nil {
		return err
	}

	listen, err := s.settingService.GetListen()
	if err != nil {
		return err
	}
	port, err := s.settingService.GetPort()
	if err != nil {
		return err
	}
	webDomain, err := s.settingService.GetWebDomain()
	if err != nil {
		return err
	}
	listenAddr := net.JoinHostPort(listen, strconv.Itoa(port))
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return err
	}

	s.certManager = network.NewCertManager(func() (string, string) {
		certFile, _ := s.settingService.GetCertFile()
		keyFile, _ := s.settingService.GetKeyFile()
		return certFile, keyFile
	}, webDomain)
	s.certManager.Start()
	network.SetActiveCertManager(s.certManager)
	listener = network.NewFlexTLSListener(listener, s.certManager)
	s.listener = listener

	s.httpServer = &http.Server{
		Handler: engine,
	}

	if s.certManager.HasCert() {
		logger.Info("Web server running HTTPS on", listener.Addr())
	} else {
		logger.Info("Web server running HTTP on", listener.Addr())
	}

	go func() {
		s.httpServer.Serve(listener)
	}()

	go s.autoCertLoop()
	s.startTask(s.ipLimitFw.Supported())

	isTgbotenabled, err := s.settingService.GetTgbotenabled()
	if (err == nil) && (isTgbotenabled) {
		tgBot := s.tgbotService.NewTgbot()
		go tgBot.Start(i18nFS)
	}

	return nil
}

func (s *Server) Stop() error {
	s.cancel()
	s.xrayService.StopXray()
	if s.ipLimitFw != nil {
		if err := s.ipLimitFw.Stop(); err != nil {
			logger.Warning("stop iplimit failed:", err)
		}
	}
	if s.cron != nil {
		s.cron.Stop()
	}
	if s.tgbotService.IsRunning() {
		s.tgbotService.Stop()
	}
	var err1 error
	var err2 error
	if s.httpServer != nil {
		err1 = s.httpServer.Shutdown(s.ctx)
	}
	if s.listener != nil {
		err2 = s.listener.Close()
	}
	if s.certManager != nil {
		s.certManager.Stop()
	}
	return common.Combine(err1, err2)
}

func (s *Server) autoCertLoop() {
	initial := time.NewTimer(2 * time.Minute)
	defer initial.Stop()
	select {
	case <-initial.C:
		(&service.AutoCertService{}).RenewIfNeeded()
	case <-s.ctx.Done():
		return
	}

	// Local expiry checks are cheap; actual ACME attempts only happen inside
	// the final 12 hours and retry every 30 minutes.
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			(&service.AutoCertService{}).RenewIfNeeded()
		case <-s.ctx.Done():
			return
		}
	}
}

func (s *Server) GetCtx() context.Context {
	return s.ctx
}

func (s *Server) GetCron() *cron.Cron {
	return s.cron
}

func (s *Server) RestartXray() error {
	return s.xrayService.RestartXray(true)
}
