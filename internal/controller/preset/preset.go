package preset

import (
	"fmt"

	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/exception"
	"github.com/welovemedia/ffmate/v2/internal/middleware"
	"github.com/welovemedia/ffmate/v2/internal/service"
	"github.com/welovemedia/ffmate/v2/internal/validate"
	"goyave.dev/goyave/v5"
	"goyave.dev/goyave/v5/util/typeutil"
)

type Service interface {
	List(page int, perPage int) (*[]model.Preset, int64, error)
	Add(preset *dto.NewPreset) (*model.Preset, error)
	Delete(uuid string) error
	Get(uuid string) (*model.Preset, error)
	Update(uuid string, preset *dto.NewPreset) (*model.Preset, error)
}

type Controller struct {
	goyave.Component
	PresetService Service
}

func (c *Controller) Init(server *goyave.Server) {
	c.PresetService = server.Service(service.Preset).(Service)
	c.Component.Init(server)
	debug.Controller.Debug("registered preset controller")
}

func (c *Controller) RegisterRoutes(router *goyave.Router) {
	router.Delete("/presets/{uuid}", c.delete).SetMeta(middleware.MetaAccess, middleware.AccessWrite)
	router.Post("/presets", c.add).ValidateBody(c.NewPresetRequest).SetMeta(middleware.MetaAccess, middleware.AccessWrite)
	router.Put("/presets/{uuid}", c.update).ValidateBody(c.NewPresetRequest).SetMeta(middleware.MetaAccess, middleware.AccessWrite)
	router.Get("/presets", c.list).ValidateQuery(validate.PaginationRequest).SetMeta(middleware.MetaAccess, middleware.AccessRead)
	router.Get("/presets/{uuid}", c.get).SetMeta(middleware.MetaAccess, middleware.AccessRead)
}

// @Summary Delete a preset
// @Description Delete a preset by its uuid
// @Tags presets
// @Param uuid path string true "the presets uuid"
// @Produce json
// @Success 204
// @ID deletePreset
// @x-mcp-access "write"
// @Router /presets/{uuid} [delete]
func (c *Controller) delete(response *goyave.Response, request *goyave.Request) {
	uuid := request.RouteParams["uuid"]
	err := c.PresetService.Delete(uuid)

	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/presets#deleting-a-preset"))
		return
	}

	response.Status(204)
}

// @Summary List all presets
// @Description	List all existing presets
// @Tags presets
// @Produce json
// @Success 200 {object} []dto.Preset
// @Param page query int false "Zero-based page index" minimum(0) default(0)
// @Param perPage query int false "Maximum number of results per page" minimum(1) maximum(100) default(100)
// @ID listPresets
// @x-mcp-access "read"
// @Router /presets [get]
func (c *Controller) list(response *goyave.Response, request *goyave.Request) {
	query := typeutil.MustConvert[*dto.Pagination](request.Query)

	presets, total, err := c.PresetService.List(query.Page.Default(0), query.PerPage.Default(100))
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/presets#listing-presets"))
		return
	}

	response.Header().Set("X-Total", fmt.Sprintf("%d", total))

	// Transform each preset to its DTO
	var presetDTOs = []dto.Preset{}
	for _, preset := range *presets {
		presetDTOs = append(presetDTOs, *preset.ToDTO())
	}

	response.JSON(200, presetDTOs)
}

// @Summary Add a new preset
// @Description	Add a new preset
// @Tags presets
// @Accept json
// @Param request body dto.NewPreset true "new preset"
// @Produce json
// @Success 200 {object} dto.Preset
// @ID createPreset
// @x-mcp-access "write"
// @x-mcp-open-world true
// @Router /presets [post]
func (c *Controller) add(response *goyave.Response, request *goyave.Request) {
	newPreset := typeutil.MustConvert[*dto.NewPreset](request.Data)

	preset, err := c.PresetService.Add(newPreset)
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/presets#creating-a-preset"))
		return
	}

	response.JSON(200, preset.ToDTO())
}

// @Summary Get a preset
// @Description	Get a single preset by its uuid
// @Tags presets
// @Produce json
// @Success 200 {object} dto.Preset
// @Param uuid path string true "the presets uuid"
// @ID getPreset
// @x-mcp-access "read"
// @Router /presets/{uuid} [get]
func (c *Controller) get(response *goyave.Response, request *goyave.Request) {
	uuid := request.RouteParams["uuid"]

	preset, err := c.PresetService.Get(uuid)
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/presets#getting-a-single-preset"))
		return
	}

	response.JSON(200, preset.ToDTO())
}

// @Summary Update a preset
// @Description	Update a preset
// @Tags presets
// @Accept json
// @Param request body dto.NewPreset true "new preset"
// @Produce json
// @Success 200 {object} dto.Preset
// @Param uuid path string true "the presets uuid"
// @ID updatePreset
// @x-mcp-access "write"
// @x-mcp-open-world true
// @Router /presets/{uuid} [put]
func (c *Controller) update(response *goyave.Response, request *goyave.Request) {
	uuid := request.RouteParams["uuid"]
	newPreset := typeutil.MustConvert[*dto.NewPreset](request.Data)

	preset, err := c.PresetService.Update(uuid, newPreset)
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/presets#updating-a-preset"))
		return
	}

	response.JSON(200, preset.ToDTO())
}
