import { createAstralApp } from './index'
import './styles'

const desktopPlatform = window.astralDesktop?.platform
if (desktopPlatform === 'darwin') document.documentElement.dataset.desktop = 'mac'
else if (desktopPlatform === 'win32') document.documentElement.dataset.desktop = 'win'
else if (desktopPlatform === 'linux') document.documentElement.dataset.desktop = 'linux'

createAstralApp().mount('#app')
