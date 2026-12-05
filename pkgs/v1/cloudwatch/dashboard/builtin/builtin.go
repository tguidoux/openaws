// Package builtin embeds the built-in OpenCloudWatch dashboards: read-only,
// cloneable dashboard bodies for common metric sources (node-exporter,
// Kubernetes, Proxmox and OpenCloudWatch's own metrics), written in PromQL
// so they work whatever intake wrote the metrics.
package builtin

import (
	_ "embed"
	"sort"
)

var (
	//go:embed host.json
	hostJSON []byte
	//go:embed kubernetes.json
	kubernetesJSON []byte
	//go:embed proxmox.json
	proxmoxJSON []byte
	//go:embed opencloudwatch.json
	opencloudwatchJSON []byte
)

// Dashboard is a built-in dashboard.
type Dashboard struct {
	// Name is the dashboard name (prefixed "builtin-" so it never clashes
	// with a dashboard created through the API).
	Name        string
	Title       string
	Description string
	Body        []byte
}

var all = map[string]Dashboard{
	"builtin-host":           {Name: "builtin-host", Title: "Host (node-exporter)", Description: "CPU, load, memory, disk and network of node-exporter hosts.", Body: hostJSON},
	"builtin-kubernetes":     {Name: "builtin-kubernetes", Title: "Kubernetes", Description: "Pods, restarts, CPU and memory from kube-state-metrics and kubelet/cAdvisor.", Body: kubernetesJSON},
	"builtin-proxmox":        {Name: "builtin-proxmox", Title: "Proxmox VE", Description: "Nodes, guests and storage from pve-exporter.", Body: proxmoxJSON},
	"builtin-opencloudwatch": {Name: "builtin-opencloudwatch", Title: "OpenCloudWatch", Description: "Self-monitoring from the opencloudwatch_* metrics.", Body: opencloudwatchJSON},
}

// All returns the built-in dashboards sorted by name.
func All() []Dashboard {
	out := make([]Dashboard, 0, len(all))
	for _, d := range all {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get returns a built-in dashboard by name.
func Get(name string) (Dashboard, bool) {
	d, ok := all[name]
	return d, ok
}
