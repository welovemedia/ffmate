package dto

type NewBatch struct {
	// Non-empty list of tasks to enqueue together under a single batch UUID.
	Tasks []*NewTask `json:"tasks" validate:"required,min=1"`
}

type Batch struct {
	UUID  string  `json:"uuid"`
	Tasks []*Task `json:"tasks"`
}
