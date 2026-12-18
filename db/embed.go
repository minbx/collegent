// Package db embeds SQL migrations so the server binary can migrate on boot.
package db

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
