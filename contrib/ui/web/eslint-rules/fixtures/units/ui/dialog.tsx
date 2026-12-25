// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, type ReactNode } from 'react'
import { cn } from '../../lib/cn'

export function Dialog({ open, onClose, label, children, className }: { open: boolean; onClose: () => void; label: string; children: ReactNode; className?: string }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const dialog = ref.current
    if (dialog === null) return
    if (open && !dialog.open) dialog.showModal()
    if (!open && dialog.open) dialog.close()
  }, [open])
  return (
    <dialog ref={ref} aria-label={label} onClose={onClose} className={cn('rounded-md bg-background p-4 shadow-lg', className)}>
      {children}
    </dialog>
  )
}
