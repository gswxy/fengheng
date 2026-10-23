import React from 'react';
import ReactDOM from 'react-dom/client';
import App from './App';
import './styles.css';

// 移动布局判定：窗口宽度 <900px，或移动 UA 且宽度 <1100px
//（fnOS 手机客户端内嵌 webview 可能谎报桌面宽度，仅靠 CSS media query 不可靠）。
function applyMobileClass() {
  const w = Math.min(
    document.documentElement.clientWidth,
    window.visualViewport ? window.visualViewport.width : window.innerWidth,
  );
  const uaMobile = /Android|iPhone|iPad|iPod|Mobile/i.test(navigator.userAgent);
  const mobile = w < 900 || (uaMobile && w < 1100);
  document.documentElement.classList.toggle('fh-mobile', mobile);
}
applyMobileClass();
window.addEventListener('resize', applyMobileClass);
window.visualViewport?.addEventListener('resize', applyMobileClass);

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
);
