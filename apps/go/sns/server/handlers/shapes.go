package handlers

import (
	"encoding/xml"
	"sort"
)

// Response shapes: member names match the AWS SNS API. Each type carries
// both XML (Query protocol) and JSON (JSON 1.0 protocol) tags.

// attrMap is an attribute map: <entry><key/><value/></entry> in XML, an
// object in JSON.
type attrMap map[string]string

// MarshalXML implements xml.Marshaler.
func (m attrMap) MarshalXML(e *xml.Encoder, start xml.StartElement) error {
	if err := e.EncodeToken(start); err != nil {
		return err
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := e.EncodeElement(struct {
			Key   string `xml:"key"`
			Value string `xml:"value"`
		}{k, m[k]}, xml.StartElement{Name: xml.Name{Local: "entry"}}); err != nil {
			return err
		}
	}
	return e.EncodeToken(start.End())
}

type xmlTopicArn struct {
	TopicArn string `xml:"TopicArn" json:"TopicArn"`
}

type xmlSubscriptionArn struct {
	SubscriptionArn string `xml:"SubscriptionArn" json:"SubscriptionArn"`
}

type xmlAttributes struct {
	Attributes attrMap `xml:"Attributes" json:"Attributes"`
}

type xmlTopic struct {
	TopicArn string `xml:"TopicArn" json:"TopicArn"`
}

type xmlListTopics struct {
	Topics    []xmlTopic `xml:"Topics>member" json:"Topics"`
	NextToken string     `xml:"NextToken,omitempty" json:"NextToken,omitempty"`
}

type xmlSubscription struct {
	SubscriptionArn string `xml:"SubscriptionArn" json:"SubscriptionArn"`
	Owner           string `xml:"Owner" json:"Owner"`
	Protocol        string `xml:"Protocol" json:"Protocol"`
	Endpoint        string `xml:"Endpoint" json:"Endpoint"`
	TopicArn        string `xml:"TopicArn" json:"TopicArn"`
}

type xmlListSubscriptions struct {
	Subscriptions []xmlSubscription `xml:"Subscriptions>member" json:"Subscriptions"`
	NextToken     string            `xml:"NextToken,omitempty" json:"NextToken,omitempty"`
}

type xmlPublish struct {
	MessageID      string `xml:"MessageId" json:"MessageId"`
	SequenceNumber string `xml:"SequenceNumber,omitempty" json:"SequenceNumber,omitempty"`
}

type xmlBatchSuccess struct {
	ID             string `xml:"Id" json:"Id"`
	MessageID      string `xml:"MessageId" json:"MessageId"`
	SequenceNumber string `xml:"SequenceNumber,omitempty" json:"SequenceNumber,omitempty"`
}

type xmlBatchFailure struct {
	ID          string `xml:"Id" json:"Id"`
	Code        string `xml:"Code" json:"Code"`
	Message     string `xml:"Message" json:"Message"`
	SenderFault bool   `xml:"SenderFault" json:"SenderFault"`
}

type xmlPublishBatch struct {
	Successful []xmlBatchSuccess `xml:"Successful>member" json:"Successful"`
	Failed     []xmlBatchFailure `xml:"Failed>member" json:"Failed"`
}

type xmlTag struct {
	Key   string `xml:"Key" json:"Key"`
	Value string `xml:"Value" json:"Value"`
}

type xmlListTags struct {
	Tags []xmlTag `xml:"Tags>member" json:"Tags"`
}

type xmlPlatformApplicationArn struct {
	PlatformApplicationArn string `xml:"PlatformApplicationArn" json:"PlatformApplicationArn"`
}

type xmlPlatformApplication struct {
	PlatformApplicationArn string  `xml:"PlatformApplicationArn" json:"PlatformApplicationArn"`
	Attributes             attrMap `xml:"Attributes" json:"Attributes"`
}

type xmlListPlatformApplications struct {
	PlatformApplications []xmlPlatformApplication `xml:"PlatformApplications>member" json:"PlatformApplications"`
	NextToken            string                   `xml:"NextToken,omitempty" json:"NextToken,omitempty"`
}

type xmlEndpointArn struct {
	EndpointArn string `xml:"EndpointArn" json:"EndpointArn"`
}

type xmlEndpoint struct {
	EndpointArn string  `xml:"EndpointArn" json:"EndpointArn"`
	Attributes  attrMap `xml:"Attributes" json:"Attributes"`
}

type xmlListEndpoints struct {
	Endpoints []xmlEndpoint `xml:"Endpoints>member" json:"Endpoints"`
	NextToken string        `xml:"NextToken,omitempty" json:"NextToken,omitempty"`
}

type xmlOptedOut struct {
	IsOptedOut bool `xml:"isOptedOut" json:"isOptedOut"`
}

type xmlListOptedOut struct {
	PhoneNumbers []string `xml:"phoneNumbers>member" json:"phoneNumbers"`
	NextToken    string   `xml:"nextToken,omitempty" json:"nextToken,omitempty"`
}

type xmlSMSAttributes struct {
	Attributes attrMap `xml:"attributes" json:"attributes"`
}
