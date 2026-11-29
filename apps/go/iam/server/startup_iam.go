package main

import (
	"fmt"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
)

// seedStartup creates the policies, groups, users and roles listed in the
// startup section, skipping entities that already exist (docker compose,
// tests, GitOps-style bootstrap).
func seedStartup(engine *iam.Engine, cfg StartupConfig, log logger.LoggerInterface) error {
	policyARN := func(ref string) string {
		if strings.HasPrefix(ref, "arn:") {
			return ref
		}
		for _, p := range cfg.Policies {
			if p.Name == ref {
				return engine.PolicyARN(pathOr(p.Path), p.Name)
			}
		}
		return fmt.Sprintf("arn:%s:iam::aws:policy/%s", engine.Partition(), ref)
	}
	for _, p := range cfg.Policies {
		if _, err := engine.GetPolicy(engine.PolicyARN(pathOr(p.Path), p.Name)); err == nil {
			continue
		}
		if _, err := engine.CreatePolicy(iam.CreatePolicyInput{PolicyName: p.Name, Path: p.Path, PolicyDocument: p.Document, Description: p.Description}); err != nil {
			return fmt.Errorf("policy %s: %w", p.Name, err)
		}
		log.Infof("created startup policy %s", p.Name)
	}
	for _, g := range cfg.Groups {
		if _, _, _, err := engine.GetGroup(g.Name, iam.Page{MaxItems: 1}); err != nil {
			if _, err := engine.CreateGroup(g.Name, g.Path); err != nil {
				return fmt.Errorf("group %s: %w", g.Name, err)
			}
			log.Infof("created startup group %s", g.Name)
		}
		for _, ref := range g.Policies {
			if err := engine.AttachPolicy(iam.KindGroup, g.Name, policyARN(ref)); err != nil {
				return fmt.Errorf("group %s policy %s: %w", g.Name, ref, err)
			}
		}
	}
	for _, u := range cfg.Users {
		if _, err := engine.GetUser(u.Name); err != nil {
			if _, err := engine.CreateUser(iam.CreateUserInput{UserName: u.Name, Path: u.Path}); err != nil {
				return fmt.Errorf("user %s: %w", u.Name, err)
			}
			log.Infof("created startup user %s", u.Name)
		}
		for _, g := range u.Groups {
			if err := engine.AddUserToGroup(g, u.Name); err != nil {
				return fmt.Errorf("user %s group %s: %w", u.Name, g, err)
			}
		}
		for _, ref := range u.Policies {
			if err := engine.AttachPolicy(iam.KindUser, u.Name, policyARN(ref)); err != nil {
				return fmt.Errorf("user %s policy %s: %w", u.Name, ref, err)
			}
		}
		for _, k := range u.AccessKeys {
			if err := engine.ImportAccessKey(u.Name, k.AccessKeyID, k.SecretAccessKey); err != nil {
				return fmt.Errorf("user %s access key %s: %w", u.Name, k.AccessKeyID, err)
			}
		}
	}
	for _, r := range cfg.Roles {
		if _, err := engine.GetRole(r.Name); err != nil {
			if _, err := engine.CreateRole(iam.CreateRoleInput{RoleName: r.Name, Path: r.Path, AssumeRolePolicyDocument: r.TrustPolicy}); err != nil {
				return fmt.Errorf("role %s: %w", r.Name, err)
			}
			log.Infof("created startup role %s", r.Name)
		}
		for _, ref := range r.Policies {
			if err := engine.AttachPolicy(iam.KindRole, r.Name, policyARN(ref)); err != nil {
				return fmt.Errorf("role %s policy %s: %w", r.Name, ref, err)
			}
		}
	}
	return nil
}

func pathOr(p string) string {
	if p == "" {
		return "/"
	}
	return p
}
