import type { ReactNode } from 'react'

export function HookSection(props: {
  id: string
  title: string
  children: ReactNode
}) {
  return (
    <section
      id={props.id}
      aria-labelledby={`${props.id}-heading`}
      className='flex min-w-0 scroll-mt-24 flex-col gap-4'
    >
      <h2
        id={`${props.id}-heading`}
        className='text-xl font-semibold tracking-tight'
      >
        {props.title}
      </h2>
      {props.children}
    </section>
  )
}

export function HookStage(props: { title: string; children: ReactNode }) {
  return (
    <div className='flex flex-col gap-2'>
      <h3 className='font-medium'>{props.title}</h3>
      {props.children}
    </div>
  )
}
