package sub

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/felixbennettio/s-ui-next/config"
	"github.com/felixbennettio/s-ui-next/logger"
	"github.com/felixbennettio/s-ui-next/middleware"
	"github.com/felixbennettio/s-ui-next/network"
	"github.com/felixbennettio/s-ui-next/service"

	"github.com/gin-gonic/gin"
)

type Server struct {
	httpServer *http.Server
	listener   net.Listener
	ctx        context.Context
	cancel     context.CancelFunc

	service.SettingService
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
	if s.SettingService.SubBehindProxy() {
		_ = engine.SetTrustedProxies([]string{"127.0.0.1", "::1"})
	} else {
		_ = engine.SetTrustedProxies(nil)
	}
	engine.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Referrer-Policy", "no-referrer")
		c.Next()
	})

	subPath, err := s.SettingService.GetSubPath()
	if err != nil {
		return nil, err
	}

	subDomain, err := s.SettingService.GetSubDomain()
	if err != nil {
		return nil, err
	}

	if subDomain != "" {
		engine.Use(middleware.DomainValidator(subDomain))
	}

	g := engine.Group(subPath)
	NewSubHandler(g)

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

	certFile, err := s.SettingService.GetSubCertFile()
	if err != nil {
		return err
	}
	keyFile, err := s.SettingService.GetSubKeyFile()
	if err != nil {
		return err
	}
	listen, err := s.SettingService.GetSubListen()
	if err != nil {
		return err
	}
	port, err := s.SettingService.GetSubPort()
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
	network.ReleaseTLS("sub")
	scheme := "http"
	if s.SettingService.SubBehindProxy() {
		scheme = "http (behind nginx)"
	} else if certFile != "" || keyFile != "" {
		c, err := network.NewTLSConfig("sub", certFile, keyFile)
		if err != nil {
			listener.Close()
			return err
		}
		listener = network.NewAutoHttpsListener(listener)
		listener = tls.NewListener(listener, c)
		scheme = "https"
	}
	logger.Info("Sub server run ", scheme, " on ", listener.Addr())
	s.listener = listener

	s.httpServer = &http.Server{
		Handler:           engine,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	go func() {
		if serveErr := s.httpServer.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			logger.Error("subscription server stopped unexpectedly: ", serveErr)
		}
	}()

	return nil
}

func (s *Server) Stop() error {
	network.ReleaseTLS("sub")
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
