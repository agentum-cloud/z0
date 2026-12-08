import rule from './no-dangerous-html.js'
import { tester } from './tester.js'

tester().run('no-dangerous-html', rule, {
  valid: [
    { code: 'const a = <div>{text}</div>', filename: 'a.tsx' },
    { code: 'el.textContent = text', filename: 'a.tsx' },
    { code: 'const html = 1; use(html)', filename: 'a.tsx' },
  ],
  invalid: [
    { code: 'const a = <div dangerouslySetInnerHTML={{ __html: x }} />', filename: 'a.tsx', errors: [{ messageId: 'html' }] },
    { code: 'el.innerHTML = x', filename: 'a.tsx', errors: [{ messageId: 'html' }] },
    { code: 'el.outerHTML = x', filename: 'a.tsx', errors: [{ messageId: 'html' }] },
    { code: 'el.insertAdjacentHTML("beforeend", x)', filename: 'a.tsx', errors: [{ messageId: 'html' }] },
  ],
})
