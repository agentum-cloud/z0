// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

/** The tooltip of an entry of the folded menu. It is for the eye: the entry has the same name, which a screen reader would say twice. */
export const tip = (name: string) => ({ children: <span aria-hidden="true">{name}</span> })
