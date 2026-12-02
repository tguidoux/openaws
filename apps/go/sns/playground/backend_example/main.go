package main

// Command backend_example shows what a backend does with OpenSNS and the
// official AWS SDK for Go (service/sns), the same code that works with AWS SNS:
//
//   - create a topic and a FAKE platform application (use GCM/APNS in production)
//   - register a device endpoint (normally done by the Flutter SDK with an app key)
//   - publish a mobile push notification to one device, to a topic, and to
//     every device of a user (OpenSNS extension: TargetArn ...:user/<id>)
//   - sign a user token for the Flutter SDK (opensns.UserToken)
//
// Run an OpenSNS server first (bazel run //apps/go/sns/server:sns-server), then:
//
//	bazel run //apps/go/sns/playground/backend_example:backend_example
import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awssns "github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sns/types"

	"github.com/tguidoux/openaws/pkgs/v1/sns"
)

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func main() {
	ctx := context.Background()
	client := awssns.New(awssns.Options{
		Region:       env("AWS_REGION", "us-east-1"),
		BaseEndpoint: aws.String(env("OPENSNS_ENDPOINT", "http://localhost:9420")),
		Credentials: credentials.NewStaticCredentialsProvider(
			env("AWS_ACCESS_KEY_ID", "AKIAIOSFODNN7EXAMPLE"), env("AWS_SECRET_ACCESS_KEY", "dev-only-not-for-production"), ""),
	})

	topic := must(client.CreateTopic(ctx, &awssns.CreateTopicInput{Name: aws.String("news")}))
	app := must(client.CreatePlatformApplication(ctx, &awssns.CreatePlatformApplicationInput{
		Name: aws.String("example-app"), Platform: aws.String("FAKE"), Attributes: map[string]string{},
	}))
	endpoint := must(client.CreatePlatformEndpoint(ctx, &awssns.CreatePlatformEndpointInput{
		PlatformApplicationArn: app.PlatformApplicationArn,
		Token:                  aws.String("example-device-token"),
		Attributes:             map[string]string{"UserId": "alice"},
	}))
	must(client.Subscribe(ctx, &awssns.SubscribeInput{
		TopicArn: topic.TopicArn, Protocol: aws.String("application"), Endpoint: endpoint.EndpointArn,
	}))
	fmt.Println("topic:   ", *topic.TopicArn)
	fmt.Println("endpoint:", *endpoint.EndpointArn)

	// One device, with a payload per push platform (MessageStructure=json).
	gcm, _ := json.Marshal(map[string]any{
		"notification": map[string]string{"title": "Order shipped", "body": "Order #42 is on its way"},
		"data":         map[string]string{"route": "/orders/42"},
	})
	apns, _ := json.Marshal(map[string]any{
		"aps":   map[string]any{"alert": map[string]string{"title": "Order shipped", "body": "Order #42 is on its way"}},
		"route": "/orders/42",
	})
	message, _ := json.Marshal(map[string]string{
		"default": "Order #42 is on its way", "GCM": string(gcm), "APNS": string(apns), "APNS_SANDBOX": string(apns),
	})
	out := must(client.Publish(ctx, &awssns.PublishInput{
		TargetArn: endpoint.EndpointArn, Message: aws.String(string(message)), MessageStructure: aws.String("json"),
	}))
	fmt.Println("published to device:", *out.MessageId)

	// Every subscriber of the topic, with a message attribute for filter policies.
	out = must(client.Publish(ctx, &awssns.PublishInput{
		TopicArn: topic.TopicArn, Subject: aws.String("Breaking news"), Message: aws.String("Something happened"),
		MessageAttributes: map[string]types.MessageAttributeValue{
			"category": {DataType: aws.String("String"), StringValue: aws.String("world")},
		},
	}))
	fmt.Println("published to topic: ", *out.MessageId)

	// Every device of a user (OpenSNS extension).
	userARN := fmt.Sprintf("arn:aws:sns:%s:%s:user/alice", env("AWS_REGION", "us-east-1"), env("OPENSNS_ACCOUNT_ID", "123456789012"))
	out = must(client.Publish(ctx, &awssns.PublishInput{
		TargetArn: aws.String(userARN), Subject: aws.String("Hi Alice"), Message: aws.String("Only for you"),
	}))
	fmt.Println("published to user:  ", *out.MessageId)

	// A user token for the Flutter SDK, signed with an app key's user secret.
	if secret := os.Getenv("OPENSNS_USER_SECRET"); secret != "" {
		fmt.Println("user token for alice:", sns.UserToken(secret, "alice", time.Now().Add(30*24*time.Hour)))
	}
	fmt.Println("open the OpenSNS UI → Test inbox to see the notifications")
}

func must[T any](v T, err error) T {
	if err != nil {
		log.Fatal(err)
	}
	return v
}
