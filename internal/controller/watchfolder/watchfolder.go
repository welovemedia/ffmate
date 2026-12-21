package watchfolder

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
	List(page int, perPage int) (*[]model.Watchfolder, int64, error)
	Add(watchfolder *dto.NewWatchfolder) (*model.Watchfolder, error)
	Delete(uuid string) error
	Get(uuid string) (*model.Watchfolder, error)
	Update(uuid string, watchfolder *dto.NewWatchfolder) (*model.Watchfolder, error)
}

type Controller struct {
	goyave.Component
	watchfolderService Service
}

func (c *Controller) Init(server *goyave.Server) {
	c.Component.Init(server)
	c.watchfolderService = server.Service(service.Watchfolder).(Service)
	debug.Controller.Debug("registered watchfolder controller")
}

func (c *Controller) RegisterRoutes(router *goyave.Router) {
	router.Delete("/watchfolders/{uuid}", c.delete).SetMeta(middleware.MetaAccess, middleware.AccessWrite)
	router.Post("/watchfolders", c.add).ValidateBody(c.NewWatchfolderRequest).SetMeta(middleware.MetaAccess, middleware.AccessWrite)
	router.Put("/watchfolders/{uuid}", c.update).ValidateBody(c.NewWatchfolderRequest).SetMeta(middleware.MetaAccess, middleware.AccessWrite)
	router.Get("/watchfolders", c.list).ValidateQuery(validate.PaginationRequest).SetMeta(middleware.MetaAccess, middleware.AccessRead)
	router.Get("/watchfolders/{uuid}", c.get).SetMeta(middleware.MetaAccess, middleware.AccessRead)
}

// @Summary Delete a watchfolder
// @Description Delete a watchfolder by its uuid
// @Tags watchfolder
// @Param uuid path string true "the watchfolders uuid"
// @Produce json
// @Success 204
// @ID deleteWatchfolder
// @x-mcp-access "write"
// @Router /watchfolders/{uuid} [delete]
func (c *Controller) delete(response *goyave.Response, request *goyave.Request) {
	uuid := request.RouteParams["uuid"]
	err := c.watchfolderService.Delete(uuid)

	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/watchfolder#deleting-a-watchfolder"))
		return
	}

	response.Status(204)
}

// @Summary List all watchfolders
// @Description List all existing watchfolders
// @Tags watchfolder
// @Produce json
// @Success 200 {object} []dto.Watchfolder
// @Param page query int false "Zero-based page index" minimum(0) default(0)
// @Param perPage query int false "Maximum number of results per page" minimum(1) maximum(100) default(100)
// @ID listWatchfolders
// @x-mcp-access "read"
// @Router /watchfolders [get]
func (c *Controller) list(response *goyave.Response, request *goyave.Request) {
	query := typeutil.MustConvert[*dto.Pagination](request.Query)

	watchfolder, total, err := c.watchfolderService.List(query.Page.Default(0), query.PerPage.Default(100))
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/watchfolder#listing-watchfolders"))
		return
	}

	response.Header().Set("X-Total", fmt.Sprintf("%d", total))

	// Transform each watchfolder to its DTO
	var watchfolderDTOs = []dto.Watchfolder{}
	for _, watchfolder := range *watchfolder {
		watchfolderDTOs = append(watchfolderDTOs, *watchfolder.ToDTO())
	}

	response.JSON(200, watchfolderDTOs)
}

// @Summary Add a new watchfolder
// @Description Add a new watchfolder
// @Tags watchfolder
// @Accept json
// @Param request body dto.NewWatchfolder true "new watchfolder"
// @Produce json
// @Success 200 {object} dto.Watchfolder
// @ID createWatchfolder
// @x-mcp-access "write"
// @Router /watchfolders [post]
func (c *Controller) add(response *goyave.Response, request *goyave.Request) {
	newWatchfolder := typeutil.MustConvert[*dto.NewWatchfolder](request.Data)

	watchfolder, err := c.watchfolderService.Add(newWatchfolder)
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/watchfolder#creating-a-watchfolder"))
		return
	}

	response.JSON(200, watchfolder.ToDTO())
}

// @Summary Get single watchfolder
// @Description	Get a single watchfolder by its uuid
// @Tags watchfolder
// @Param uuid path string true "the watchfolders uuid"
// @Produce json
// @Success 200 {object} dto.Watchfolder
// @ID getWatchfolder
// @x-mcp-access "read"
// @Router /watchfolders/{uuid} [get]
func (c *Controller) get(response *goyave.Response, request *goyave.Request) {
	uuid := request.RouteParams["uuid"]

	watchfolder, err := c.watchfolderService.Get(uuid)
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/watchfolder#getting-a-single-watchfolder"))
		return
	}

	response.JSON(200, watchfolder.ToDTO())
}

// @Summary Update a watchfolder
// @Description Update a watchfolder
// @Tags watchfolder
// @Accept json
// @Param request body dto.NewWatchfolder true "new watchfolder"
// @Produce json
// @Success 200 {object} dto.Watchfolder
// @Param uuid path string true "the watchfolders uuid"
// @ID updateWatchfolder
// @x-mcp-access "write"
// @Router /watchfolders/{uuid} [put]
func (c *Controller) update(response *goyave.Response, request *goyave.Request) {
	uuid := request.RouteParams["uuid"]
	newWebhook := typeutil.MustConvert[*dto.NewWatchfolder](request.Data)

	watchfolder, err := c.watchfolderService.Update(uuid, newWebhook)
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/watchfolder#updating-a-watchfolder"))
		return
	}

	response.JSON(200, watchfolder.ToDTO())
}
