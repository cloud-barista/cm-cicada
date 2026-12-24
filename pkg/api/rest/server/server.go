package server

import (
	"crypto/subtle"
	"fmt"
	"net"
	"strings"

	"github.com/cloud-barista/cm-cicada/common"
	"github.com/cloud-barista/cm-cicada/lib/config"
	_ "github.com/cloud-barista/cm-cicada/pkg/api/rest/docs" // Cicada Documentation
	"github.com/cloud-barista/cm-cicada/pkg/api/rest/middlewares"
	"github.com/cloud-barista/cm-cicada/pkg/api/rest/route"
	"github.com/jollaman999/utils/logger"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

const (
	infoColor   = "\033[1;34m%s\033[0m"
	noticeColor = "\033[1;36m%s\033[0m"
)

const (
	website = " https://github.com/cloud-barista/cm-cicada"
)

func getLocalIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		logger.Println(logger.ERROR, true, err)
		return ""
	}
	defer func() {
		_ = conn.Close()
	}()
	localAddr := conn.LocalAddr().(*net.UDPAddr)
	localIP := strings.Split(localAddr.String(), ":")
	if len(localIP) == 0 {
		logger.Println(logger.ERROR, true, "Failed to get local IP.")
		return ""
	}

	return localIP[0]
}

// @title CM-Cicada REST API
// @version latest
// @description Workflow management module

// @license.name Apache 2.0
// @license.url http://www.apache.org/licenses/LICENSE-2.0.html

// @BasePath /cicada

func Init() {
	e := echo.New()

	e.Use(middlewares.CustomLogger())

	if config.IsAPIAuthEnabled() {
		expectedUser := config.CMCicadaConfig.CMCicada.API.Username
		expectedPass := config.CMCicadaConfig.CMCicada.API.Password
		if expectedUser == "" || expectedPass == "" {
			logger.Panicln(logger.ERROR, true, "API auth is enabled but username or password is empty")
		}
		e.Use(middleware.BasicAuthWithConfig(middleware.BasicAuthConfig{
			Skipper: func(c echo.Context) bool {
				p := c.Request().URL.Path
				if p == "" || p == "/" || p == "/cicada" || p == "/cicada/" || p == "/cicada/readyz" {
					return true
				}
				return strings.HasPrefix(p, "/cicada/api")
			},
			Validator: func(username, password string, c echo.Context) (bool, error) {
				userOK := subtle.ConstantTimeCompare([]byte(username), []byte(expectedUser)) == 1
				passOK := subtle.ConstantTimeCompare([]byte(password), []byte(expectedPass)) == 1
				return userOK && passOK, nil
			},
		}))
	}

	// Hide Echo Banner
	e.HideBanner = true

	route.TaskComponent(e)
	route.TaskType(e)
	route.WorkflowTemplate(e)
	route.Workflow(e)
	route.Connection(e)
	route.Example(e)
	route.RegisterSwagger(e)
	route.RegisterUtility(e)

	// Display API Docs Dashboard when server starts
	endpoint := getLocalIP() + ":" + config.CMCicadaConfig.CMCicada.Listen.Port
	apiDocsDashboard := " http://" + endpoint + "/" + strings.ToLower(common.ShortModuleName) + "/api/index.html"

	fmt.Println("\n ")
	fmt.Println(" CM-Cicada repository:")
	fmt.Printf(infoColor, website)
	fmt.Println("\n ")
	fmt.Println(" API Docs Dashboard:")
	fmt.Printf(noticeColor, apiDocsDashboard)
	fmt.Println("\n ")

	err := e.Start(config.CMCicadaConfig.CMCicada.Listen.Host + ":" + config.CMCicadaConfig.CMCicada.Listen.Port)
	logger.Panicln(logger.ERROR, true, err)
}
