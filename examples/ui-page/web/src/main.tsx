import { start } from '@agentum-cloud/z0-ui'
import { Board } from './board.tsx'

// each page that main.go names with ui.Page, by its path
start({ pages: { '/board': Board } })
