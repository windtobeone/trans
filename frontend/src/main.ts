import { createApp } from 'vue'
import { createVuestic } from 'vuestic-ui'
import 'vuestic-ui/css'
import 'material-design-icons-iconfont/dist/material-design-icons.css'
import './styles/theme.css'
import App from './App.vue'

const app = createApp(App)

app.use(
  createVuestic({
    config: {
      components: {
        VaModal: {
          withoutTransitions: true,
        },
      },
      colors: {
        currentPresetName: 'warmPaper',
        presets: {
          warmPaper: {
            primary: '#2C62D6',
            secondary: '#6B6860',
            success: '#15803D',
            info: '#2563EB',
            warning: '#D97706',
            danger: '#DC2626',
            backgroundPrimary: '#F3F1EC',
            backgroundSecondary: '#FAF8F4',
            backgroundElement: '#EFECE4',
            backgroundBorder: '#DFD9CE',
            textPrimary: '#292824',
            textInverted: '#FAF8F4',
          },
          warmDark: {
            primary: '#5B8EF4',
            secondary: '#A5A095',
            success: '#34D399',
            info: '#60A5FA',
            warning: '#FBBF24',
            danger: '#F87171',
            backgroundPrimary: '#1C1B18',
            backgroundSecondary: '#252420',
            backgroundElement: '#2E2C27',
            backgroundBorder: '#38352E',
            textPrimary: '#ECE9E0',
            textInverted: '#1C1B18',
          },
        },
      },
    },
  }),
)

app.mount('#app')
