package core

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/felixbennettio/s-ui-next/logger"
	"github.com/felixbennettio/s-ui-next/util/common"

	sb "github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/adapter"
	C "github.com/sagernet/sing-box/constant"
	_ "github.com/sagernet/sing-box/experimental/clashapi"
	_ "github.com/sagernet/sing-box/experimental/v2rayapi"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	_ "github.com/sagernet/sing-box/transport/v2rayquic"
	F "github.com/sagernet/sing/common/format"
	"github.com/sagernet/sing/service"
)

var (
	managerMu        sync.RWMutex
	globalCtx        context.Context
	inbound_manager  adapter.InboundManager
	outbound_manager adapter.OutboundManager
	service_manager  adapter.ServiceManager
	endpoint_manager adapter.EndpointManager
	router           adapter.Router
	factory          log.Factory
)

type Core struct {
	lifecycle sync.Mutex
	instance  atomic.Pointer[Box]
}

func NewCore() *Core {
	managerMu.Lock()
	globalCtx = context.Background()
	globalCtx = sb.Context(globalCtx, InboundRegistry(), OutboundRegistry(), EndpointRegistry(), DNSTransportRegistry(), ServiceRegistry())
	managerMu.Unlock()
	return &Core{}
}

func (c *Core) GetCtx() context.Context {
	managerMu.RLock()
	defer managerMu.RUnlock()
	return globalCtx
}

func (c *Core) GetInstance() *Box {
	if c == nil {
		return nil
	}
	return c.instance.Load()
}

func (c *Core) Start(sbConfig []byte) error {
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()
	if c.IsRunning() {
		return nil
	}
	ctx := context.Background()
	ctx = sb.Context(ctx, InboundRegistry(), OutboundRegistry(), EndpointRegistry(), DNSTransportRegistry(), ServiceRegistry())
	var opt option.Options
	err := opt.UnmarshalJSONContext(ctx, sbConfig)
	if err != nil {
		logger.Error("Unmarshal config err:", err.Error())
		return err
	}

	instance, err := NewBox(Options{
		Context: ctx,
		Options: opt,
	})
	if err != nil {
		return err
	}

	err = instance.Start()
	if err != nil {
		_ = instance.Close()
		return err
	}

	ctx = service.ContextWith(ctx, c)
	managerMu.Lock()
	globalCtx = ctx
	factory = instance.logFactory
	inbound_manager = service.FromContext[adapter.InboundManager](ctx)
	outbound_manager = service.FromContext[adapter.OutboundManager](ctx)
	service_manager = service.FromContext[adapter.ServiceManager](ctx)
	endpoint_manager = service.FromContext[adapter.EndpointManager](ctx)
	router = service.FromContext[adapter.Router](ctx)
	managerMu.Unlock()

	c.instance.Store(instance)
	return nil
}

// ValidateConfig parses and constructs the complete embedded sing-box
// configuration without opening listeners. It uses the exact registries and
// sing-box version used by the running panel, and also verifies route
// outbound references (which sing-box otherwise resolves lazily at runtime).
func (c *Core) ValidateConfig(sbConfig []byte) error {
	ctx := context.Background()
	ctx = sb.Context(ctx, InboundRegistry(), OutboundRegistry(), EndpointRegistry(), DNSTransportRegistry(), ServiceRegistry())
	var opt option.Options
	if err := opt.UnmarshalJSONContext(ctx, sbConfig); err != nil {
		return err
	}
	if err := validateRouteOutbounds(opt); err != nil {
		return err
	}
	instance, err := NewBox(Options{Context: ctx, Options: opt})
	if err != nil {
		return err
	}
	return instance.Close()
}

func validateRouteOutbounds(opt option.Options) error {
	if opt.Route == nil {
		return nil
	}
	validTags := make(map[string]struct{}, len(opt.Outbounds)+len(opt.Endpoints)+1)
	for i, ob := range opt.Outbounds {
		tag := ob.Tag
		if tag == "" {
			tag = F.ToString(i)
		}
		validTags[tag] = struct{}{}
	}
	for i, ep := range opt.Endpoints {
		tag := ep.Tag
		if tag == "" {
			tag = F.ToString(i)
		}
		validTags[tag] = struct{}{}
	}
	// Mirrors outbound.Manager.Start: when no outbounds are configured and
	// route.final is unset, sing-box initializes a fallback "direct" outbound.
	if len(opt.Outbounds) == 0 && opt.Route.Final == "" {
		validTags["direct"] = struct{}{}
	}
	if opt.Route.Final != "" {
		if _, ok := validTags[opt.Route.Final]; !ok {
			return common.NewErrorf("default outbound not found: %s", opt.Route.Final)
		}
	}
	return validateRouteRuleOutbounds(opt.Route.Rules, validTags)
}

func validateRouteRuleOutbounds(rules []option.Rule, validTags map[string]struct{}) error {
	for i, rule := range rules {
		switch rule.Type {
		case "", C.RuleTypeDefault:
			if err := validateRuleActionOutbound(rule.DefaultOptions.RuleAction, validTags); err != nil {
				return common.NewErrorf("route rule[%d]: %v", i, err)
			}
		case C.RuleTypeLogical:
			if err := validateRuleActionOutbound(rule.LogicalOptions.RuleAction, validTags); err != nil {
				return common.NewErrorf("route rule[%d]: %v", i, err)
			}
			if err := validateRouteRuleOutbounds(rule.LogicalOptions.Rules, validTags); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateRuleActionOutbound(action option.RuleAction, validTags map[string]struct{}) error {
	switch action.Action {
	case "", C.RuleActionTypeRoute:
		tag := action.RouteOptions.Outbound
		if tag != "" {
			if _, ok := validTags[tag]; !ok {
				return common.NewErrorf("outbound not found: %s", tag)
			}
		}
	case C.RuleActionTypeBypass:
		tag := action.BypassOptions.Outbound
		if tag != "" {
			if _, ok := validTags[tag]; !ok {
				return common.NewErrorf("outbound not found: %s", tag)
			}
		}
	}
	return nil
}

func (c *Core) Stop() error {
	if c == nil {
		return nil
	}
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()
	instance := c.instance.Swap(nil)
	managerMu.Lock()
	inbound_manager = nil
	outbound_manager = nil
	service_manager = nil
	endpoint_manager = nil
	router = nil
	factory = nil
	managerMu.Unlock()
	if instance == nil {
		return nil
	}
	return instance.Close()
}

func (c *Core) IsRunning() bool {
	if c == nil {
		return false
	}
	return c.instance.Load() != nil
}
