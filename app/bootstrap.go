package app

import (
	"log"
	"net/http"

	"github.com/joho/godotenv"
	"github.com/not-empty/grit-microframework-go/app/config"
	"github.com/not-empty/grit-microframework-go/app/database"
	"github.com/not-empty/grit-microframework-go/app/router"
	route "github.com/not-empty/grit-microframework-go/app/router/routes"
	"github.com/not-empty/grit-microframework-go/app/telemetry"

	_ "github.com/not-empty/grit-microframework-go/app/router/domains"
	_ "github.com/not-empty/grit-microframework-go/app/router/registry"
)

func Bootstrap() {
	if err := godotenv.Load(); err != nil {
		log.Println("Warning: No .env file found")
	}

	config.LoadConfig()
	if err := config.ValidateSecurityConfig(config.AppConfig); err != nil {
		panic(err.Error())
	}
	route.ValidateAuthConfig()
	telemetry.Init()

	dbConfig := database.LoadDatabaseConfig()
	db := database.Init(dbConfig)
	router.RegisterRoutes(db)
}

func StartServer() {
	port := config.AppConfig.AppPort

	log.Printf("Server starting on :%s", port)
	log.Fatal(http.ListenAndServe(":"+port, telemetry.Handler(http.DefaultServeMux)))
}
