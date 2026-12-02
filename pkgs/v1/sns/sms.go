package sns

import (
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

const smsAttributesSetting = "sms-attributes"

// settableSMSAttributes are the account SMS attributes of SetSMSAttributes.
var settableSMSAttributes = map[string]bool{
	"MonthlySpendLimit": true, "DeliveryStatusIAMRole": true, "DeliveryStatusSuccessSamplingRate": true,
	"DefaultSenderID": true, "DefaultSMSType": true, "UsageReportS3Bucket": true,
}

// SMSAttributes returns the account SMS attributes (all, or only names).
func (e *Engine) SMSAttributes(names []string) (map[string]string, error) {
	attrs := map[string]string{}
	err := e.store.View(func(r kv.Reader) error {
		err := kv.GetJSON(r, bucketSettings, smsAttributesSetting, &attrs)
		if isNotFound(err) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if attrs["DefaultSMSType"] == "" {
		attrs["DefaultSMSType"] = "Promotional"
	}
	if len(names) == 0 {
		return attrs, nil
	}
	out := map[string]string{}
	for _, n := range names {
		if v, ok := attrs[n]; ok {
			out[n] = v
		}
	}
	return out, nil
}

// SetSMSAttributes updates account SMS attributes.
func (e *Engine) SetSMSAttributes(set map[string]string) error {
	for k, v := range set {
		if !settableSMSAttributes[k] {
			return errInvalidParameter("Attributes Reason: Unknown attribute %s", k)
		}
		if k == "DefaultSMSType" && v != "Promotional" && v != "Transactional" {
			return errInvalidParameter("DefaultSMSType must be Promotional or Transactional")
		}
	}
	return e.store.Update(func(tx kv.Tx) error {
		attrs := map[string]string{}
		if err := kv.GetJSON(tx, bucketSettings, smsAttributesSetting, &attrs); err != nil && !isNotFound(err) {
			return err
		}
		for k, v := range set {
			attrs[k] = v
		}
		return kv.PutJSON(tx, bucketSettings, smsAttributesSetting, attrs)
	})
}

// IsOptedOut reports whether a phone number opted out of SMS.
func (e *Engine) IsOptedOut(phone string) (bool, error) {
	if !phoneRe.MatchString(phone) {
		return false, errInvalidParameter("PhoneNumber")
	}
	out := false
	err := e.store.View(func(r kv.Reader) error {
		_, err := r.Get(bucketOptOut, phone)
		if err == nil {
			out = true
			return nil
		}
		if isNotFound(err) {
			return nil
		}
		return err
	})
	return out, err
}

// OptOut records a phone number opt-out (STOP reply, web UI).
func (e *Engine) OptOut(phone string) error {
	if !phoneRe.MatchString(phone) {
		return errInvalidParameter("PhoneNumber")
	}
	return e.store.Update(func(tx kv.Tx) error {
		return tx.Put(bucketOptOut, phone, []byte(e.now().Format("2006-01-02T15:04:05Z")))
	})
}

// OptIn removes a phone number opt-out.
func (e *Engine) OptIn(phone string) error {
	if !phoneRe.MatchString(phone) {
		return errInvalidParameter("PhoneNumber")
	}
	return e.store.Update(func(tx kv.Tx) error { return tx.Delete(bucketOptOut, phone) })
}

// ListOptedOut lists opted-out phone numbers.
func (e *Engine) ListOptedOut(page Page) ([]string, string, error) {
	var phones []string
	err := e.store.View(func(r kv.Reader) error {
		entries, err := r.List(bucketOptOut, "")
		for _, en := range entries {
			phones = append(phones, en.Key)
		}
		return err
	})
	if err != nil {
		return nil, "", err
	}
	sort.Strings(phones)
	out, next := paginate(phones, func(s string) string { return s }, page)
	return out, next, nil
}
