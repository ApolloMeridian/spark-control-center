package domain

import "time"

type CapacityFilter struct {
	From, To                       time.Time
	Namespaces                     []string
	Owner, Image, Source, Workflow string
	User                           User
	SQL                            bool
}

type CapacityReport struct {
	RetentionDays  int             `json:"retentionDays"`
	BucketMinutes  int             `json:"bucketMinutes"`
	Points         []CapacityPoint `json:"points"`
	Groups         []CapacityGroup `json:"groups"`
	Pools          []CapacityPool  `json:"pools"`
	SQL            []SQLTier       `json:"sql,omitempty"`
	SQLUnavailable bool            `json:"sqlUnavailable,omitempty"`
	Engine         []EnginePoint   `json:"engine,omitempty"`
}
type CapacityPoint struct {
	At       time.Time       `json:"at"`
	Request  ResourceAmount  `json:"request"`
	Used     *ResourceAmount `json:"used"`
	Peak     *ResourceAmount `json:"peak"`
	Samples  int             `json:"samples"`
	Complete int             `json:"complete"`
}
type CapacityGroup struct {
	Namespace    string          `json:"namespace"`
	Application  string          `json:"application"`
	UID          string          `json:"uid"`
	Owner        string          `json:"owner"`
	Image        string          `json:"image"`
	Workflow     string          `json:"workflow"`
	Role         string          `json:"role"`
	Samples      int             `json:"samples"`
	Complete     int             `json:"complete"`
	Instances    int             `json:"instances"`
	Request      ResourceAmount  `json:"request"`
	Used         *ResourceAmount `json:"used"`
	Peak         *ResourceAmount `json:"peak"`
	PodPeak      *ResourceAmount `json:"podPeak"`
	PodRequest   ResourceAmount  `json:"podRequest"`
	MinInstances int             `json:"minInstances"`
}
type CapacityPool struct {
	Pressure  *float64        `json:"pressure"`
	At        time.Time       `json:"at"`
	Pool      string          `json:"pool"`
	Capacity  *ResourceAmount `json:"capacity"`
	Remaining *ResourceAmount `json:"remaining"`
	Requested ResourceAmount  `json:"requested"`
	Used      *ResourceAmount `json:"used"`
}
type SQLTier struct {
	Tier     string  `json:"tier"`
	Count    int     `json:"count"`
	Duration float64 `json:"duration"`
	Queue    float64 `json:"queue"`
}
type EnginePoint struct {
	At        time.Time      `json:"at"`
	Request   ResourceAmount `json:"request"`
	Engines   int            `json:"engines"`
	Executors int            `json:"executors"`
	Queries   int            `json:"queries"`
}
type EngineUsage struct {
	Request            ResourceAmount
	Engines, Executors int
}
