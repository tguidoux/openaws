package main

import (
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/sns"
	"github.com/tguidoux/openaws/pkgs/v1/sns/delivery"
)

// buildProviders creates the delivery providers from the configuration. The
// returned Fake (nil when disabled) backs the FAKE platform and the UI test
// inbox.
func buildProviders(cfg ProvidersConfig, log logger.LoggerInterface) (map[string]delivery.Provider, *delivery.Fake, error) {
	providers := map[string]delivery.Provider{}

	httpProvider := delivery.NewHTTP(delivery.HTTPOptions{
		AllowPrivateNetworks: cfg.HTTP.AllowPrivateNetworks,
		Timeout:              time.Duration(cfg.HTTP.TimeoutSeconds) * time.Second,
	})
	providers[sns.ProtocolHTTP] = httpProvider
	providers[sns.ProtocolHTTPS] = httpProvider
	providers[sns.ProtocolSQS] = delivery.NewSQS(delivery.SQSOptions{
		Endpoint: cfg.SQS.Endpoint, AccessKeyID: cfg.SQS.AccessKeyID, SecretAccessKey: cfg.SQS.SecretAccessKey,
	})

	if cfg.Email.Host != "" {
		smtp, err := delivery.NewSMTP(delivery.SMTPOptions{
			Host: cfg.Email.Host, Port: cfg.Email.Port, Username: cfg.Email.Username, Password: cfg.Email.Password,
			From: cfg.Email.From, TLS: cfg.Email.TLS,
		})
		if err != nil {
			return nil, nil, err
		}
		providers[sns.ProtocolEmail] = smtp
		providers[sns.ProtocolEmailJSON] = smtp
	}

	switch cfg.SMS.Type {
	case "log":
		providers[sns.ProtocolSMS] = delivery.LogSMS{Log: log}
	case "twilio":
		t, err := delivery.NewTwilio(delivery.TwilioOptions{
			AccountSID: cfg.SMS.Twilio.AccountSID, AuthToken: cfg.SMS.Twilio.AuthToken,
			From: cfg.SMS.Twilio.From, MessagingServiceSID: cfg.SMS.Twilio.MessagingServiceSID,
		})
		if err != nil {
			return nil, nil, err
		}
		providers[sns.ProtocolSMS] = t
	}

	apns := delivery.NewAPNS(delivery.APNSOptions{})
	providers[sns.PlatformGCM] = delivery.NewFCM(delivery.FCMOptions{})
	providers[sns.PlatformAPNS] = apns
	providers[sns.PlatformAPNSSandbox] = apns
	providers[sns.PlatformWebPush] = delivery.NewWebPush(delivery.WebPushOptions{AllowPrivateNetworks: cfg.HTTP.AllowPrivateNetworks})

	var fake *delivery.Fake
	if cfg.Fake.IsEnabled() {
		fake = delivery.NewFake(500)
		providers[sns.PlatformFake] = fake
		if cfg.Fake.Capture {
			for k := range providers {
				providers[k] = fake
			}
			for _, k := range []string{sns.ProtocolEmail, sns.ProtocolEmailJSON, sns.ProtocolSMS} {
				providers[k] = fake
			}
		}
	}
	return providers, fake, nil
}
