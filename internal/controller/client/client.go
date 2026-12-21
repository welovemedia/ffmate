package client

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
	List(page int, perPage int) (*[]model.Client, int64, error)
}

type Controller struct {
	goyave.Component
	clientService Service
}

func (c *Controller) Init(server *goyave.Server) {
	c.Component.Init(server)
	c.clientService = c.Server().Service(service.Client).(Service)
	debug.Controller.Debug("registered client controller")
}

func (c *Controller) RegisterRoutes(router *goyave.Router) {
	router.Get("/clients", c.list).ValidateQuery(validate.PaginationRequest).SetMeta(middleware.MetaAccess, middleware.AccessRead)
}

// @Summary List all clients
// @Description List all existing client
// @Tags clients
// @Param page query int false "Zero-based page index" minimum(0) default(0)
// @Param perPage query int false "Maximum number of results per page" minimum(1) maximum(100) default(100)
// @Produce json
// @Success 200 {object} []dto.Client
// @ID listClients
// @x-mcp-access "read"
// @Router /clients [get]
func (c *Controller) list(response *goyave.Response, request *goyave.Request) {
	query := typeutil.MustConvert[*dto.Pagination](request.Query)

	clients, total, err := c.clientService.List(query.Page.Default(0), query.PerPage.Default(100))
	if err != nil {
		response.JSON(400, exception.HTTPBadRequest(err, "https://docs.ffmate.io/docs/ffmate-internals#client-endpoint"))
		return
	}

	response.Header().Set("X-Total", fmt.Sprintf("%d", total))

	// Transform each client to its DTO
	var clientDTOs = []dto.Client{}
	for _, client := range *clients {
		clientDTOs = append(clientDTOs, *client.ToDTO())
	}

	response.JSON(200, clientDTOs)
}
