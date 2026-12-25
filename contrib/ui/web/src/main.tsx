// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { App } from './app'
import { readConfig } from './config'
import './index.css'

const container = document.getElementById('root')
if (container === null) throw new Error('the page has no #root')

createRoot(container).render(
  <StrictMode>
    <App config={readConfig(document)} />
  </StrictMode>,
)
