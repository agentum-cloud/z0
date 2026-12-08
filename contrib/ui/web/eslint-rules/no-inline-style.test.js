import rule from './no-inline-style.js'
import { tester } from './tester.js'

tester().run('no-inline-style', rule, {
  valid: [
    { code: 'const a = <div className="p-2" />', filename: 'a.tsx' },
    { code: 'const a = <div data-style="x" />', filename: 'a.tsx' },
    { code: 'const style = { color: 1 }; export default style', filename: 'a.tsx' },
  ],
  invalid: [
    { code: 'const a = <div style={{ color: "x" }} />', filename: 'a.tsx', errors: [{ messageId: 'style' }] },
    { code: 'const a = <Button style={s} />', filename: 'a.tsx', errors: [{ messageId: 'style' }] },
    { code: 'const a = <p style="x" />', filename: 'a.tsx', errors: [{ messageId: 'style' }] },
  ],
})
