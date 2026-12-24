// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { App } from './app'
import { ConfigFault } from './components/config-fault'
import { ConfigError, readConfig } from './config'
import './index.css'
import { shareNonce } from './lib/nonce'

/** The page of the config, or the screen that says why there is none: a config of another version must not be a blank page. */
function start() {
  try {
    return <App config={readConfig(document)} />
  } catch (error) {
    if (error instanceof ConfigError) return <ConfigFault error={error} />
    throw error
  }
}

const container = document.getElementById('root')
if (container === null) throw new Error('the page has no #root')

shareNonce(document)
createRoot(container).render(<StrictMode>{start()}</StrictMode>)
