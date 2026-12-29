import type { ComponentProps } from 'react'

const looks = {
  primary: 'border border-transparent bg-brand text-on-brand not-disabled:hover:bg-brand-hover',
  danger: 'border border-transparent bg-danger-fill text-on-danger not-disabled:hover:bg-danger-fill-hover',
  secondary: 'border border-line-strong bg-control text-text not-disabled:hover:border-line-hover not-disabled:hover:bg-control-hover',
}
type Look = keyof typeof looks

/** Also for a link that looks like a button. */
export const buttonClass = (look: Look = 'secondary') =>
  `inline-flex min-h-8 shrink-0 items-center justify-center gap-2 rounded-control px-3 text-mini whitespace-nowrap transition-colors ${looks[look]}`

export const Button = ({ look, type = 'button', className = '', ...rest }: ComponentProps<'button'> & { look?: Look }) =>
  <button type={type} className={`${buttonClass(look)} disabled:opacity-50 ${className}`} {...rest} />
