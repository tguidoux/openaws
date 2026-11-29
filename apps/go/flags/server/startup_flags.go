package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/flags"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
)

// seedStartupApplications creates the applications, environments and
// feature flag profiles listed in startup.applications, skipping resources
// that already exist (by name). A profile's flags are stored as a first
// hosted version and deployed to every listed environment, so a fresh
// server is immediately usable (docker compose, tests, demos).
func seedStartupApplications(engine *flags.Engine, apps []StartupApplication, log logger.LoggerInterface) error {
	ctx := flags.WithActor(context.Background(), "startup")
	for _, sa := range apps {
		app, err := findOrCreateApp(ctx, engine, sa)
		if err != nil {
			return err
		}
		envs := map[string]*flags.Environment{}
		for _, name := range sa.Environments {
			env, err := findOrCreateEnv(ctx, engine, app.Id, name)
			if err != nil {
				return err
			}
			envs[name] = env
		}
		for _, sp := range sa.Profiles {
			if err := seedProfile(ctx, engine, app, envs, sp, log); err != nil {
				return fmt.Errorf("startup application %q profile %q: %w", sa.Name, sp.Name, err)
			}
		}
	}
	return nil
}

func findOrCreateApp(ctx context.Context, engine *flags.Engine, sa StartupApplication) (*flags.Application, error) {
	var found *flags.Application
	err := engine.Store().View(func(r kv.Reader) error {
		app, err := engine.ResolveApplication(r, sa.Name)
		if err == nil {
			found = app
			return nil
		}
		if flags.IsNotFound(err) {
			return nil
		}
		return err
	})
	if err != nil || found != nil {
		return found, err
	}
	return engine.CreateApplication(ctx, sa.Name, sa.Description, nil)
}

func findOrCreateEnv(ctx context.Context, engine *flags.Engine, appID, name string) (*flags.Environment, error) {
	var found *flags.Environment
	err := engine.Store().View(func(r kv.Reader) error {
		env, err := engine.ResolveEnvironment(r, appID, name)
		if err == nil {
			found = env
			return nil
		}
		if flags.IsNotFound(err) {
			return nil
		}
		return err
	})
	if err != nil || found != nil {
		return found, err
	}
	return engine.CreateEnvironment(ctx, appID, name, "", nil, nil)
}

func seedProfile(ctx context.Context, engine *flags.Engine, app *flags.Application, envs map[string]*flags.Environment, sp StartupProfile, log logger.LoggerInterface) error {
	var existing *flags.ConfigurationProfile
	err := engine.Store().View(func(r kv.Reader) error {
		p, err := engine.ResolveProfile(r, app.Id, sp.Name)
		if err == nil {
			existing = p
			return nil
		}
		if flags.IsNotFound(err) {
			return nil
		}
		return err
	})
	if err != nil {
		return err
	}
	if existing != nil {
		return nil
	}
	p, err := engine.CreateConfigurationProfile(ctx, app.Id, flags.CreateProfileInput{
		Name: sp.Name, LocationUri: flags.LocationHosted, Type: schema.ProfileTypeFeatureFlags,
	})
	if err != nil {
		return err
	}
	if len(sp.Flags) == 0 {
		return nil
	}
	doc := schema.New()
	for key, f := range sp.Flags {
		doc.Flags[key] = schema.FlagDefinition{Name: f.Name, Description: f.Description}
		value := schema.FlagValue{"enabled": f.Enabled}
		for k, v := range f.Attributes {
			value[k] = v
		}
		if len(f.Attributes) > 0 {
			def := doc.Flags[key]
			def.Attributes = map[string]schema.Attribute{}
			for k, v := range f.Attributes {
				def.Attributes[k] = schema.Attribute{Constraints: schema.Constraints{Type: jsonType(v)}}
			}
			doc.Flags[key] = def
		}
		doc.Values[key] = value
	}
	// Round-trip through JSON so attribute values use the decoded types.
	content, err := doc.Marshal()
	if err != nil {
		return err
	}
	var normalised schema.Document
	if err := json.Unmarshal(content, &normalised); err != nil {
		return err
	}
	if err := normalised.Validate(); err != nil {
		return err
	}
	v, err := engine.CreateHostedConfigurationVersion(ctx, app.Id, p.Id, flags.CreateVersionInput{
		Content: content, ContentType: "application/json", Description: "Seeded at startup",
	})
	if err != nil {
		return err
	}
	for name, env := range envs {
		if _, err := engine.Publish(ctx, app.Id, env.Id, p.Id, v.VersionNumber, flags.StrategyInstant, "Seeded at startup"); err != nil {
			return fmt.Errorf("deploying to %s: %w", name, err)
		}
	}
	log.Infof("seeded feature flag profile %q in application %q (%d flags)", sp.Name, app.Name, len(sp.Flags))
	return nil
}

func jsonType(v any) string {
	switch t := v.(type) {
	case bool:
		return "boolean"
	case int, int64, float64:
		return "number"
	case []any:
		if len(t) > 0 {
			if _, ok := t[0].(string); !ok {
				return "number[]"
			}
		}
		return "string[]"
	default:
		return "string"
	}
}
