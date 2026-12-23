package postgres

const insert = `INSERT INTO users (id) VALUES ($1)` // the store of core writes every table
