package s3

import "time"

// Owner is the canonical owner of buckets and objects.
type Owner struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
}

// Versioning states of a bucket ("" = never enabled).
const (
	VersioningEnabled   = "Enabled"
	VersioningSuspended = "Suspended"
)

// Bucket is a stored bucket.
type Bucket struct {
	Name         string            `json:"name"`
	CreationDate time.Time         `json:"creationDate"`
	Region       string            `json:"region"`
	Versioning   string            `json:"versioning,omitempty"`
	Tags         map[string]string `json:"tags,omitempty"`
	Policy       string            `json:"policy,omitempty"`
	CORS         []CORSRule        `json:"cors,omitempty"`
	// ObjectCount and Size are maintained for the UI and metrics (current
	// versions only).
	ObjectCount int64 `json:"objectCount"`
	Size        int64 `json:"size"`
}

// CORSRule is one rule of a bucket CORS configuration.
type CORSRule struct {
	ID             string   `json:"id,omitempty"`
	AllowedMethods []string `json:"allowedMethods"`
	AllowedOrigins []string `json:"allowedOrigins"`
	AllowedHeaders []string `json:"allowedHeaders,omitempty"`
	ExposeHeaders  []string `json:"exposeHeaders,omitempty"`
	MaxAgeSeconds  int      `json:"maxAgeSeconds,omitempty"`
}

// Checksum is the stored checksum of an object or part.
type Checksum struct {
	Algorithm string `json:"algorithm,omitempty"`
	Value     string `json:"value,omitempty"`
	Type      string `json:"type,omitempty"`
}

// ObjectMeta are the user-settable attributes of an object.
type ObjectMeta struct {
	ContentType        string            `json:"contentType,omitempty"`
	ContentEncoding    string            `json:"contentEncoding,omitempty"`
	ContentDisposition string            `json:"contentDisposition,omitempty"`
	ContentLanguage    string            `json:"contentLanguage,omitempty"`
	CacheControl       string            `json:"cacheControl,omitempty"`
	Expires            string            `json:"expires,omitempty"`
	StorageClass       string            `json:"storageClass,omitempty"`
	WebsiteRedirect    string            `json:"websiteRedirect,omitempty"`
	Metadata           map[string]string `json:"metadata,omitempty"`
}

// Object is one stored version of an object (or a delete marker).
type Object struct {
	Bucket       string            `json:"bucket"`
	Key          string            `json:"key"`
	VersionID    string            `json:"versionId"`
	DeleteMarker bool              `json:"deleteMarker,omitempty"`
	LastModified time.Time         `json:"lastModified"`
	ETag         string            `json:"etag,omitempty"`
	Size         int64             `json:"size"`
	DataID       string            `json:"dataId,omitempty"`
	Meta         ObjectMeta        `json:"meta"`
	Tags         map[string]string `json:"tags,omitempty"`
	Checksum     Checksum          `json:"checksum,omitempty"`
	// PartsCount and PartSizes describe multipart objects (partNumber reads).
	PartsCount int     `json:"partsCount,omitempty"`
	PartSizes  []int64 `json:"partSizes,omitempty"`
	// IsLatest is computed when listing versions (not stored).
	IsLatest bool `json:"-"`
}

// QuotedETag returns the ETag as written on the wire ("<etag>").
func (o *Object) QuotedETag() string { return `"` + o.ETag + `"` }

// StorageClassOrDefault returns the storage class (STANDARD by default).
func (o *Object) StorageClassOrDefault() string {
	if o.Meta.StorageClass == "" {
		return "STANDARD"
	}
	return o.Meta.StorageClass
}

// Upload is an in-progress multipart upload.
type Upload struct {
	Bucket            string            `json:"bucket"`
	Key               string            `json:"key"`
	UploadID          string            `json:"uploadId"`
	Initiated         time.Time         `json:"initiated"`
	Meta              ObjectMeta        `json:"meta"`
	Tags              map[string]string `json:"tags,omitempty"`
	ChecksumAlgorithm string            `json:"checksumAlgorithm,omitempty"`
	ChecksumType      string            `json:"checksumType,omitempty"`
}

// Part is an uploaded part of a multipart upload.
type Part struct {
	PartNumber   int       `json:"partNumber"`
	ETag         string    `json:"etag"`
	Size         int64     `json:"size"`
	DataID       string    `json:"dataId"`
	LastModified time.Time `json:"lastModified"`
	Checksum     Checksum  `json:"checksum,omitempty"`
}
