package task

import (
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/validate"
	"goyave.dev/goyave/v5"
	v "goyave.dev/goyave/v5/validation"
)

// missing reports whether the given field of the object containing the field under validation is absent or empty
func missing(field string) func(ctx *v.Context) bool {
	return func(ctx *v.Context) bool {
		data, ok := ctx.Parent.(map[string]any)
		if !ok {
			return false
		}
		val, exists := data[field]
		return !exists || val == nil || val == ""
	}
}

// taskRules are the rules of a single new task; prefix is the path of the task object
// ("" for the request body itself, "tasks[]." for the tasks of a batch)
func taskRules(prefix string) v.RuleSet {
	return v.RuleSet{
		{Path: prefix + "name", Rules: v.List{v.String(), v.Required()}},

		{Path: prefix + "command", Rules: v.List{
			v.String(),
			v.WithMessage(v.RequiredIf(missing("preset")), "Either command or preset must be set"),
		}},
		{Path: prefix + "preset", Rules: v.List{
			v.String(),
			v.WithMessage(v.RequiredIf(missing("command")), "Either command or preset must be set"),
		}},

		{Path: prefix + "priority", Rules: v.List{v.Int(), v.Min(0)}},
		{Path: prefix + "retries", Rules: v.List{v.Int(), v.Min(0)}},

		{Path: prefix + "inputFile", Rules: v.List{v.String()}},
		{Path: prefix + "outputFile", Rules: v.List{v.String()}},

		{Path: prefix + "metadata", Rules: v.List{v.Object()}},

		{Path: prefix + "labels", Rules: v.List{v.Array(), v.Max(5)}},
		{Path: prefix + "labels[]", Rules: v.List{v.String(), v.Min(1), v.Max(32)}},

		{Path: prefix + "webhooks", Rules: v.List{v.Array()}},
		{Path: prefix + "webhooks[].url", Rules: v.List{validate.PreserveValue(v.URL()), v.Required()}},
		{Path: prefix + "webhooks[].event", Rules: v.List{v.String(), v.Required(), v.In(dto.WebhookEventNames(dto.TaskWebhookEvents))}},

		{Path: prefix + "preProcessing", Rules: v.List{v.Object()}},
		{Path: prefix + "preProcessing.scriptPath", Rules: v.List{v.String()}},
		{Path: prefix + "preProcessing.sidecarPath", Rules: v.List{v.String()}},
		{Path: prefix + "preProcessing.importSidecar", Rules: v.List{v.Bool()}},

		{Path: prefix + "postProcessing", Rules: v.List{v.Object()}},
		{Path: prefix + "postProcessing.scriptPath", Rules: v.List{v.String()}},
		{Path: prefix + "postProcessing.sidecarPath", Rules: v.List{v.String()}},
	}
}

func NewTaskRequest(_ *goyave.Request) v.RuleSet {
	return append(v.RuleSet{
		{Path: v.CurrentElement, Rules: v.List{v.Object()}},
	}, taskRules("")...)
}

// NewBatchRequest validates a batch: a non-empty list of tasks, each with the rules of NewTaskRequest
func NewBatchRequest(_ *goyave.Request) v.RuleSet {
	return append(v.RuleSet{
		{Path: v.CurrentElement, Rules: v.List{v.Object()}},
		{Path: "tasks", Rules: v.List{v.Array(), v.Required(), v.Min(1)}},
		{Path: "tasks[]", Rules: v.List{v.Object()}},
	}, taskRules("tasks[].")...)
}

func NewFilterRequest(_ *goyave.Request) v.RuleSet {
	return v.RuleSet{
		{Path: "status", Rules: v.List{v.String()}},
	}
}
