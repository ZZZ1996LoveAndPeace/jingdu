import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import App from './App';
import { getBasePath } from './lib/api';
import './styles/app.css';

// Register SW only on direct origin / Cloudflare Access PWA (skip inside fnOS /app/jingdu iframe).
if ('serviceWorker' in navigator && getBasePath() === '') {
  window.addEventListener('load', () => {
    navigator.serviceWorker.register('/sw.js').catch(() => {});
  });
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>
);
