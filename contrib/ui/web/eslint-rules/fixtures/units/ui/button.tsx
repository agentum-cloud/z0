// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { Slot } from '@radix-ui/react-slot'
import { cva, type VariantProps } from 'class-variance-authority'
import type { ComponentProps } from 'react'
import { cn } from '../../lib/cn'

const buttonVariants = cva('inline-flex items-center gap-2 rounded-md text-sm font-medium focus-visible:outline-none disabled:opacity-50', {
  variants: {
    variant: { default: 'bg-primary text-primary-foreground', outline: 'border border-input bg-background' },
    size: { default: 'h-9 px-4', sm: 'h-8 px-3' },
  },
  defaultVariants: { variant: 'default', size: 'default' },
})

export function Button({ className, variant, size, asChild = false, ref, ...props }: ComponentProps<'button'> & VariantProps<typeof buttonVariants> & { asChild?: boolean }) {
  const Comp = asChild ? Slot : 'button'
  return <Comp data-slot="button" ref={ref} className={cn(buttonVariants({ variant, size, className }))} {...props} />
}
