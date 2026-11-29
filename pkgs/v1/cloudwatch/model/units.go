package model

import "strings"

// UnitNone is the CloudWatch unit for unit-less metrics.
const UnitNone = "None"

// StandardUnits are the units accepted by CloudWatch PutMetricData.
var StandardUnits = map[string]bool{
	"Seconds": true, "Microseconds": true, "Milliseconds": true,
	"Bytes": true, "Kilobytes": true, "Megabytes": true, "Gigabytes": true, "Terabytes": true,
	"Bits": true, "Kilobits": true, "Megabits": true, "Gigabits": true, "Terabits": true,
	"Percent": true, "Count": true,
	"Bytes/Second": true, "Kilobytes/Second": true, "Megabytes/Second": true, "Gigabytes/Second": true, "Terabytes/Second": true,
	"Bits/Second": true, "Kilobits/Second": true, "Megabits/Second": true, "Gigabits/Second": true, "Terabits/Second": true,
	"Count/Second": true, UnitNone: true,
}

// foreignUnits maps Datadog unit names and OTLP UCUM codes to CloudWatch units.
var foreignUnits = map[string]string{
	// Datadog
	"nanosecond": UnitNone, "microsecond": "Microseconds", "millisecond": "Milliseconds", "second": "Seconds",
	"byte": "Bytes", "kibibyte": "Kilobytes", "kilobyte": "Kilobytes", "mebibyte": "Megabytes", "megabyte": "Megabytes",
	"gibibyte": "Gigabytes", "gigabyte": "Gigabytes", "tebibyte": "Terabytes", "terabyte": "Terabytes",
	"bit": "Bits", "kilobit": "Kilobits", "megabit": "Megabits", "gigabit": "Gigabits",
	"percent": "Percent", "fraction": UnitNone,
	"hit": "Count", "request": "Count", "error": "Count", "operation": "Count", "event": "Count", "packet": "Count",
	// OTLP (UCUM)
	"us": "Microseconds", "ms": "Milliseconds", "s": "Seconds",
	"By": "Bytes", "KiBy": "Kilobytes", "KBy": "Kilobytes", "MiBy": "Megabytes", "MBy": "Megabytes",
	"GiBy": "Gigabytes", "GBy": "Gigabytes", "TiBy": "Terabytes", "TBy": "Terabytes",
	"Kibit": "Kilobits", "kbit": "Kilobits", "Mibit": "Megabits", "Mbit": "Megabits", "Gbit": "Gigabits",
	"%": "Percent", "1": UnitNone,
	"By/s": "Bytes/Second", "KiBy/s": "Kilobytes/Second", "MiBy/s": "Megabytes/Second",
	"bit/s": "Bits/Second", "Kibit/s": "Kilobits/Second", "Mibit/s": "Megabits/Second",
	"1/s": "Count/Second",
}

// NormalizeUnit maps a CloudWatch, Datadog or UCUM unit to a CloudWatch unit.
// Unknown units become "None".
func NormalizeUnit(u string) string {
	if u == "" {
		return UnitNone
	}
	if StandardUnits[u] {
		return u
	}
	if cw, ok := foreignUnits[u]; ok {
		return cw
	}
	if cw, ok := foreignUnits[strings.ToLower(u)]; ok {
		return cw
	}
	// UCUM annotations such as "{requests}" are counts.
	if strings.HasPrefix(u, "{") && strings.HasSuffix(u, "}") {
		return "Count"
	}
	if strings.HasPrefix(u, "{") && strings.HasSuffix(u, "}/s") {
		return "Count/Second"
	}
	return UnitNone
}
