import React from 'react'
import ReactDOM from 'react-dom/client'
import App from './App'
import './design/tokens.css'
import './styles.css'
import './select.css'
import './integrations.css'
import './design/product.css'
import './design/refinements.css'
import './design/paper.css'
import './design/workbench-header.css'

// A native customizable picker shares the page's key events. Let Escape close
// the picker before the dialog's document-level Escape handler sees the key.
function handlePickerEscape(event:KeyboardEvent){
 if(event.key==='Escape'&&CSS.supports('appearance','base-select')&&document.querySelector('select:open'))event.stopPropagation()
}
document.addEventListener('keydown',handlePickerEscape,true)
if(import.meta.hot)import.meta.hot.dispose(()=>document.removeEventListener('keydown',handlePickerEscape,true))

ReactDOM.createRoot(document.getElementById('root')!).render(<React.StrictMode><App /></React.StrictMode>)
