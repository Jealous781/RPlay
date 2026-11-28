import './app.css';
import { mount } from 'svelte';
import App from './App.svelte';
import { initTheme } from './theme.svelte';

initTheme();

const target = document.getElementById('app');
if (!target) {
  throw new Error('Root #app element not found');
}

const app = mount(App, { target });

if (typeof window !== 'undefined' && 'serviceWorker' in navigator) {
  window.addEventListener('load', () => {
    navigator.serviceWorker.register('/sw.js', { scope: '/' }).catch((err) => {
      console.warn('Service worker registration failed:', err);
    });
  });
}

export default app;
