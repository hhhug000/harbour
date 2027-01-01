import { useId } from "react"

import type { App } from "@/lib/api"
import { cn } from "@/lib/utils"

/** Harbour's mark: an anchor over a wave. Also in public/favicon.svg. */
export function Mark({ className }: { className?: string }) {
  const clip = useId()
  return (
    <svg viewBox="0 0 32 32" className={className} aria-hidden>
      <clipPath id={clip}>
        <rect width="32" height="32" rx="8" />
      </clipPath>
      <g clipPath={`url(#${clip})`}>
        <path d="M0 0h32v32H0z" fill="#1f5eea" />
        <path d="M0 23c4-3 8-3 12 0s8 3 12 0 6-2.500 8-2v11H0z" fill="#0b3aa8" />
      </g>
      <g fill="none" stroke="#fff" strokeWidth="2.200" strokeLinecap="round" strokeLinejoin="round">
        <circle cx="16" cy="8.500" r="2.500" />
        <path d="M16 11v14M12 14.500h8M8 18a8 8 0 0 0 16 0" />
      </g>
    </svg>
  )
}

/** A container ship coming in at dusk, past a lighthouse. Wide leaves out most of the sky and water. */
export function Scene({ className, wide }: { className?: string; wide?: boolean }) {
  const id = useId()
  const boxes: [number, number, string][] = [
    [300, 452, "#5b9bff"],
    [352, 452, "#dbe8ff"],
    [404, 452, "#2f6df2"],
    [456, 452, "#8fbaff"],
    [326, 426, "#2f6df2"],
    [378, 426, "#8fbaff"],
    [430, 426, "#5b9bff"],
    [378, 400, "#dbe8ff"],
  ]
  return (
    <svg viewBox={wide ? "60 250 740 350" : "0 0 800 800"} preserveAspectRatio={wide ? "xMidYMid slice" : "xMidYMax slice"} className={className} aria-hidden>
      <defs>
        <linearGradient id={`${id}sky`} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#0a1c4d" />
          <stop offset="1" stopColor="#2c6cf0" />
        </linearGradient>
        <linearGradient id={`${id}beam`} x1="1" y1="0" x2="0" y2="0">
          <stop offset="0" stopColor="#fff" stopOpacity=".5" />
          <stop offset="1" stopColor="#fff" stopOpacity="0" />
        </linearGradient>
      </defs>
      <path d="M0 0h800v800H0z" fill={`url(#${id}sky)`} />
      <g fill="#fff" opacity=".7">
        {[90, 170, 260, 390, 470, 560, 730].map((x, i) => (
          <circle key={x} cx={x} cy={70 + ((i * 83) % 190)} r={i % 3 ? 1.5 : 2.4} />
        ))}
      </g>
      <path d="M0 470c90-60 170-50 250-14s170 10 250-22 200-40 300 6v120H0z" fill="#1b4fc4" />
      <path d="M664 296 120 180v170z" fill={`url(#${id}beam)`} />
      <path d="M560 560c10-46 60-70 116-70s110 20 124 50v60H560z" fill="#0a2a78" />
      <path d="m646 500 10-184h32l10 184z" fill="#e9f1ff" />
      <path d="m672 316h16l10 184h-26z" fill="#b9d0fb" />
      <path d="m652.500 380 2-34h35l2 34zM648 456l2-38h44l2 38z" fill="#1f5eea" />
      <path d="M650 316h44v-8h-44zM658 308v-24h28v24z" fill="#0a1c4d" />
      <path d="M663 288h18v16h-18z" fill="#fff" />
      <path d="m652 284 20-18 20 18z" fill="#0a1c4d" />
      <path d="M0 548c60-16 120-16 200 0s140 16 200 0 140-16 200 0 140 16 200 0v252H0z" fill="#123f9f" />
      {boxes.map(([x, y, fill]) => (
        <g key={`${x} ${y}`}>
          <path d={`M${x} ${y}h49v23h-49z`} fill={fill} />
          <path d={`M${x + 12} ${y + 4}v15m12-15v15m12-15v15`} stroke="#0a1c4d" strokeOpacity=".18" strokeWidth="2" />
        </g>
      ))}
      <path d="M222 474v-66h52v66z" fill="#e9f1ff" />
      <path d="M230 418h36v10h-36z" fill="#123f9f" />
      <path d="M238 408v-24h16v24z" fill="#2f6df2" />
      <path d="M190 476h352l-34 92H222z" fill="#071640" />
      <path d="M196 492h340l-5 13H201z" fill="#e9f1ff" opacity=".85" />
      <path d="M0 580c70-22 130-22 200 0s130 22 200 0 130-22 200 0 130 22 200 0v220H0z" fill="#0d3286" />
      <path d="M0 650c70-22 130-22 200 0s130 22 200 0 130-22 200 0 130 22 200 0v150H0z" fill="#0a2768" />
      <path d="M0 724c70-20 130-20 200 0s130 20 200 0 130-20 200 0 130 20 200 0v76H0z" fill="#081d50" />
    </svg>
  )
}

/** The project's front page, or waves with its initial until there is a picture. */
export function Preview({ app, className }: { app: App; className?: string }) {
  if (app.screenshot)
    return (
      <img
        src={`/api/apps/${app.id}/screenshot?at=${app.screenshot}`}
        alt={`Front page of ${app.name}`}
        width={1280}
        height={800}
        loading="lazy"
        className={cn("block aspect-[16/10] w-full bg-white object-cover object-top", className)}
      />
    )
  return (
    <div className={cn("relative grid aspect-[16/10] w-full place-items-center overflow-hidden bg-[#dfeaff] dark:bg-[#0e1f4a]", className)}>
      <svg viewBox="0 0 320 200" preserveAspectRatio="none" className="absolute inset-0 size-full" aria-hidden>
        <path d="M0 128c30-14 54-14 80 0s54 14 80 0 54-14 80 0 54 14 80 0v72H0z" className="fill-[#bcd3ff] dark:fill-[#15307a]" />
        <path d="M0 150c30-14 54-14 80 0s54 14 80 0 54-14 80 0 54 14 80 0v50H0z" className="fill-[#8fb4ff] dark:fill-[#1b43ad]" />
        <path d="M0 174c30-12 54-12 80 0s54 12 80 0 54-12 80 0 54 12 80 0v26H0z" className="fill-[#4d86f7] dark:fill-[#2459dc]" />
      </svg>
      <span className="relative mb-[14%] text-5xl font-semibold text-[#1b4fc4] uppercase dark:text-[#a9c6ff]" aria-hidden>
        {app.name.slice(0, 1)}
      </span>
    </div>
  )
}
