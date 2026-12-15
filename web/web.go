package web

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"embed"
	"errors"
	"html/template"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/felixbennettio/s-ui-next/api"
	"github.com/felixbennettio/s-ui-next/config"
	"github.com/felixbennettio/s-ui-next/logger"
	"github.com/felixbennettio/s-ui-next/middleware"
	"github.com/felixbennettio/s-ui-next/network"
	"github.com/felixbennettio/s-ui-next/service"

	"github.com/gin-contrib/gzip"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

//go:embed *
var content embed.FS

type Server struct {
	httpServer     *http.Server
	listener       net.Listener
	ctx            context.Context
	cancel         context.CancelFunc
	settingService service.SettingService
}

func NewServer() *Server {
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{
		ctx:    ctx,
		cancel: cancel,
	}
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
	if s.settingService.WebBehindProxy() {
		_ = engine.SetTrustedProxies([]string{"127.0.0.1", "::1"})
	} else {
		_ = engine.SetTrustedProxies(nil)
	}

	// Load the HTML template
	t := template.New("").Funcs(engine.FuncMap)
	template, err := t.ParseFS(content, "html/index.html")
	if err != nil {
		return nil, err
	}
	engine.SetHTMLTemplate(template)

	base_url, err := s.settingService.GetWebPath()
	if err != nil {
		return nil, err
	}

	webDomain, err := s.settingService.GetWebDomain()
	if err != nil {
		return nil, err
	}

	if webDomain != "" {
		engine.Use(middleware.DomainValidator(webDomain))
	}

	secret, err := s.settingService.GetSecret()
	if err != nil {
		return nil, err
	}

	engine.Use(gzip.Gzip(gzip.DefaultCompression))
	assetsBasePath := base_url + "assets/"

	authKey := sha256.Sum256(append([]byte("s-ui-session-auth:"), secret...))
	encKey := sha256.Sum256(append([]byte("s-ui-session-enc:"), secret...))
	store := cookie.NewStore(authKey[:], encKey[:])
	store.Options(sessions.Options{
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	engine.Use(sessions.Sessions("s-ui-next", store))

	engine.Use(func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		c.Header("Cache-Control", "no-store")
		c.Next()
	})

	// Serve the assets folder without directory listings or SPA NoRoute fallback.
	assetsFS, err := fs.Sub(content, "html/assets")
	if err != nil {
		return nil, err
	}

	assetFS := noDirListingFS{http.FS(assetsFS)}
	assetFileServer := http.StripPrefix(assetsBasePath, http.FileServer(assetFS))
	assetHandler := func(c *gin.Context) {
		f, openErr := assetFS.Open(c.Param("filepath"))
		if openErr != nil {
			c.Header("Cache-Control", "no-store")
			c.String(http.StatusNotFound, "")
			return
		}
		_ = f.Close()
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
		assetFileServer.ServeHTTP(c.Writer, c.Request)
	}
	engine.GET(assetsBasePath+"*filepath", assetHandler)
	engine.HEAD(assetsBasePath+"*filepath", assetHandler)

	group_apiv2 := engine.Group(base_url + "apiv2")
	apiv2 := api.NewAPIv2Handler(group_apiv2)
	group_apiv3 := engine.Group(base_url + "apiv3")
	api.NewAPIv3Handler(group_apiv3, apiv2)

	group_api := engine.Group(base_url + "api")
	api.NewAPIHandler(group_api, apiv2)

	// Serve index.html as the entry point
	// Handle all other routes by serving index.html
	engine.NoRoute(func(c *gin.Context) {
		if c.Request.URL.Path == strings.TrimSuffix(base_url, "/") {
			c.Redirect(http.StatusTemporaryRedirect, base_url)
			return
		}
		if !strings.HasPrefix(c.Request.URL.Path, base_url) {
			c.String(http.StatusNotFound, "")
			return
		}
		if strings.HasPrefix(c.Request.URL.Path, assetsBasePath) || c.Request.URL.Path == strings.TrimSuffix(assetsBasePath, "/") {
			c.Header("Cache-Control", "no-store")
			c.String(http.StatusNotFound, "")
			return
		}
		if c.Request.URL.Path != base_url+"login" && !api.IsLogin(c) {
			c.Redirect(http.StatusTemporaryRedirect, base_url+"login")
			return
		}
		if c.Request.URL.Path == base_url+"login" && api.IsLogin(c) {
			c.Redirect(http.StatusTemporaryRedirect, base_url)
			return
		}
		c.HTML(http.StatusOK, "index.html", gin.H{"BASE_URL": base_url})
	})

	return engine, nil
}

func (s *Server) Start() (err error) {
	if s.ctx == nil || s.ctx.Err() != nil {
		s.ctx, s.cancel = context.WithCancel(context.Background())
	}
	//This is an anonymous function, no function name
	defer func() {
		if err != nil {
			s.Stop()
		}
	}()

	engine, err := s.initRouter()
	if err != nil {
		return err
	}

	certFile, err := s.settingService.GetCertFile()
	if err != nil {
		return err
	}
	keyFile, err := s.settingService.GetKeyFile()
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
	listenAddr := net.JoinHostPort(listen, strconv.Itoa(port))
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return err
	}
	// auto-https (ported from shenaba/2s-ui): certificates are served through a
	// hot-reloading tls.Config, so a renewal or an applied certificate takes
	// effect without restarting; behind the generated nginx proxy the server
	// runs plaintext and nginx terminates TLS.
	network.ReleaseTLS("web")
	scheme := "http"
	if s.settingService.WebBehindProxy() {
		scheme = "http (behind nginx)"
	} else if certFile != "" || keyFile != "" {
		c, err := network.NewTLSConfig("web", certFile, keyFile)
		if err != nil {
			listener.Close()
			return err
		}
		listener = network.NewAutoHttpsListener(listener)
		listener = tls.NewListener(listener, c)
		scheme = "https"
	}
	logger.Info("web server run ", scheme, " on ", listener.Addr())
	s.listener = listener

	s.httpServer = &http.Server{
		Handler:           engine,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	go func() {
		if serveErr := s.httpServer.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			logger.Error("web server stopped unexpectedly: ", serveErr)
		}
	}()

	return nil
}

func (s *Server) Stop() error {
	network.ReleaseTLS("web")
	httpServer := s.httpServer
	listener := s.listener
	s.httpServer = nil
	s.listener = nil
	var err error
	if httpServer != nil {
		shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 30*time.Second)
		err = httpServer.Shutdown(shutdownCtx)
		cancelShutdown()
		if err != nil {
			if s.cancel != nil {
				s.cancel()
			}
			if listener != nil {
				_ = listener.Close()
			}
			return err
		}
	} else if listener != nil {
		err = listener.Close()
		if err != nil {
			if s.cancel != nil {
				s.cancel()
			}
			return err
		}
	}
	if s.cancel != nil {
		s.cancel()
	}
	return nil
}

func (s *Server) GetCtx() context.Context {
	return s.ctx
}

type noDirListingFS struct {
	fs http.FileSystem
}

func (n noDirListingFS) Open(name string) (http.File, error) {
	f, err := n.fs.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, fs.ErrNotExist
	}
	return f, nil
}
