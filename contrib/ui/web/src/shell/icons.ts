// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The icons a group of the menu may have, by the names an application gives them in Go (`ui.MenuIcon`), which are those of locales/icons.json.
import { Banknote, Bot, Box, Building2, Calendar, ChartColumn, FileText, Headset, type LucideIcon, ShoppingCart, Truck, Users, Wrench } from 'lucide-react'

export const ICONS: Readonly<Record<string, LucideIcon>> = {
  agent: Bot,
  box: Box,
  building: Building2,
  calendar: Calendar,
  cart: ShoppingCart,
  chart: ChartColumn,
  document: FileText,
  money: Banknote,
  people: Users,
  support: Headset,
  tool: Wrench,
  truck: Truck,
}
