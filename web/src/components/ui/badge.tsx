import { cva, type VariantProps } from "class-variance-authority"
import type { ComponentProps } from "react"

import { cn } from "@/lib/utils"

const badgeVariants = cva("inline-flex shrink-0 items-center rounded-md border px-2 py-0.5 text-xs font-medium", {
  variants: {
    variant: {
      neutral: "bg-muted text-muted-foreground",
      good: "border-transparent bg-emerald-600/15 text-emerald-700 dark:text-emerald-400",
      busy: "border-transparent bg-sky-600/15 text-sky-700 dark:text-sky-400",
      bad: "border-transparent bg-destructive/15 text-destructive",
    },
  },
  defaultVariants: { variant: "neutral" },
})

export function Badge({ className, variant, ...props }: ComponentProps<"span"> & VariantProps<typeof badgeVariants>) {
  return <span className={cn(badgeVariants({ variant, className }))} {...props} />
}
