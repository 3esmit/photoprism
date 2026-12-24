package entity

// SimilarityScan records per-algorithm settings and the published match generation.
type SimilarityScan struct {
	Algorithm   string `gorm:"primaryKey;size:48"`
	Generation  string `gorm:"size:40"`
	Manifest    string `gorm:"size:64"`
	Minimum     float64
	Incremental bool
}

// SimilarityPrint caches a versioned signature and the revision of its inputs.
type SimilarityPrint struct {
	Algorithm string `gorm:"primaryKey;size:48"`
	FileUID   string `gorm:"column:file_uid;primaryKey;size:42"`
	Revision  string `gorm:"size:80"`
	Data      []byte `gorm:"size:16777216"`
}

// SimilarityMatch contains the strongest direct evidence between two originals for one scan.
type SimilarityMatch struct {
	Generation string `gorm:"primaryKey;size:40"`
	LeftUID    string `gorm:"column:left_uid;primaryKey;size:42"`
	RightUID   string `gorm:"column:right_uid;primaryKey;size:42"`
	LeftHash   string `gorm:"size:40"`
	RightHash  string `gorm:"size:40"`
	Inputs     string `gorm:"size:64"`
	Algorithm  string `gorm:"size:48;index"`
	Score      float64
	Native     float64
	Detail     string `gorm:"size:512"`
}

// SimilarityStackMember preserves an item's identity and membership in a similarity stack.
type SimilarityStackMember struct {
	PhotoUID  string `gorm:"column:photo_uid;primaryKey;size:42"`
	CenterUID string `gorm:"column:center_uid;index;size:42"`
}

// SimilarityReviewDecision hides a confirmed finding for the reviewing user.
// AlbumUID links sequence decisions to their chronological album.
type SimilarityReviewDecision struct {
	Owner    string `gorm:"primaryKey;size:42"`
	LeftUID  string `gorm:"primaryKey;size:80"`
	RightUID string `gorm:"primaryKey;size:80"`
	AlbumUID string `gorm:"size:42;not null;default:''"`
}

// SimilarityDistinctPair is a library-wide decision about two indexed photos.
// It remains applicable when a different matching algorithm finds the same pair.
type SimilarityDistinctPair struct {
	LeftUID    string `gorm:"primaryKey;size:42"`
	RightUID   string `gorm:"primaryKey;size:42"`
	ReviewedBy string `gorm:"size:42;not null"`
}
