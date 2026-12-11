/* main.js — 贵恒主题交互脚本
 *
 * 设计要点：
 *   - 无框架、无构建步骤，与 CMS 主题体系一致；
 *   - 交互文案/多语言一律从 DOM 读取，不在 JS 里硬编码；
 *   - 移动端菜单与桌面端下拉分开处理，避免同一元素两套行为冲突。
 */
(function () {
  'use strict';

  // 只恢复由菜单点击产生的选中态，不把直接访问的首页默认标亮。
  var menuLinks = document.querySelectorAll('#site-nav a, .inline-header .header-cta');
  var pendingKey = 'guheng.pendingMenu';
  function paintMenu(path) {
    menuLinks.forEach(function (a) {
      if (a.pathname === path) a.setAttribute('aria-current', 'page');
      else a.removeAttribute('aria-current');
    });
  }
  function restoreMenu() {
    var path = (history.state || {}).guhengMenu;
    try {
      var pending = sessionStorage.getItem(pendingKey);
      sessionStorage.removeItem(pendingKey);
      if (pending === location.pathname) {
        path = pending;
        history.replaceState(Object.assign({}, history.state, {guhengMenu: path}), '');
      }
    } catch (_) {}
    paintMenu(path === location.pathname ? path : null);
  }
  window.addEventListener('pageshow', restoreMenu);
  menuLinks.forEach(function (a) {
    a.addEventListener('click', function (e) {
      if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey || a.origin !== location.origin) return;
      paintMenu(a.pathname);
      try { sessionStorage.setItem(pendingKey, a.pathname); } catch (_) {}
    });
  });

  // 移动端：汉堡按钮切换主导航
  var toggle = document.querySelector('.menu-toggle');
  var nav = document.getElementById('site-nav');
  if (toggle && nav) {
    toggle.addEventListener('click', function () {
      var open = nav.classList.toggle('open');
      toggle.setAttribute('aria-expanded', open ? 'true' : 'false');
    });
  }

  // 鼠标悬停打开整个产品组；触屏和键盘仍可操作箭头按钮。
  var items = document.querySelectorAll('.menu-item');
  Array.prototype.forEach.call(items, function (item) {
    var btn = item.querySelector('button');
    if (!btn) return;
    item.addEventListener('pointerenter', function (e) {
      if (e.pointerType !== 'mouse') return;
      item.classList.add('open');
      btn.setAttribute('aria-expanded', 'true');
    });
    item.addEventListener('pointerleave', function (e) {
      if (e.pointerType !== 'mouse') return;
      item.classList.remove('open');
      btn.setAttribute('aria-expanded', 'false');
    });
    btn.addEventListener('click', function (e) {
      e.stopPropagation();
      var willOpen = !item.classList.contains('open');
      Array.prototype.forEach.call(items, function (other) {
        other.classList.remove('open');
        var ob = other.querySelector('button');
        if (ob) ob.setAttribute('aria-expanded', 'false');
      });
      if (willOpen) {
        item.classList.add('open');
        btn.setAttribute('aria-expanded', 'true');
      }
    });
  });

  // 点击页面空白处收起下拉
  document.addEventListener('click', function (e) {
    Array.prototype.forEach.call(items, function (item) {
      if (!item.contains(e.target)) {
        item.classList.remove('open');
        var ob = item.querySelector('button');
        if (ob) ob.setAttribute('aria-expanded', 'false');
      }
    });
  });

  // 键盘可达性：Escape 关闭所有展开项
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape') return;
    if (nav) nav.classList.remove('open');
    if (toggle) toggle.setAttribute('aria-expanded', 'false');
    Array.prototype.forEach.call(items, function (item) {
      item.classList.remove('open');
      var ob = item.querySelector('button');
      if (ob) ob.setAttribute('aria-expanded', 'false');
    });
  });

  // 正文内嵌视频 iframe 懒加载
  var frames = document.querySelectorAll('.entry-content iframe');
  Array.prototype.forEach.call(frames, function (f) {
    if (!f.hasAttribute('loading')) f.setAttribute('loading', 'lazy');
  });

  document.addEventListener('DOMContentLoaded', function () {
    // 右下角微信悬浮：点按图标在左侧弹出/收起二维码
    var wxBtn = document.querySelector('.float-wechat');
    var wxPop = document.querySelector('.float-wechat-pop');
    if (wxBtn && wxPop) {
      wxBtn.addEventListener('click', function (e) {
        e.preventDefault();
        wxPop.classList.toggle('open');
      });
      document.addEventListener('click', function (e) {
        if (wxPop.classList.contains('open') && !wxPop.contains(e.target) && !wxBtn.contains(e.target)) {
          wxPop.classList.remove('open');
        }
      });
    }

    // 桌面端无对应应用时复制联系方式并提示；移动端交给系统拨号/邮件
    var ua = navigator.userAgent || '';
    if (/Android|iPhone|iPad|iPod|Opera Mini|IEMobile|Windows Phone|Mobile/i.test(ua)) return;

    var toastEl = null;
    var toastTimer = null;

    function legacyCopy(text) {
      try {
        var ta = document.createElement('textarea');
        ta.value = text;
        ta.setAttribute('readonly', '');
        ta.style.cssText = 'position:fixed;top:0;left:-9999px;opacity:0';
        document.body.appendChild(ta);
        ta.select();
        document.execCommand('copy');
        document.body.removeChild(ta);
      } catch (err) {}
    }

    function copyText(text) {
      try {
        if (navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard.writeText(text)['catch'](function () { legacyCopy(text); });
          return;
        }
      } catch (err) {}
      legacyCopy(text);
    }

    function showToast(html) {
      if (!toastEl) {
        toastEl = document.createElement('div');
        toastEl.className = 'float-toast';
        toastEl.setAttribute('role', 'status');
        toastEl.setAttribute('aria-live', 'polite');
        document.body.appendChild(toastEl);
      }
      toastEl.innerHTML = html;
      toastEl.classList.remove('show');
      void toastEl.offsetWidth;
      toastEl.classList.add('show');
      clearTimeout(toastTimer);
      toastTimer = setTimeout(function () { toastEl.classList.remove('show'); }, 6000);
    }

    function bindClickData(selector, isEmail) {
      var el = document.querySelector(selector);
      if (!el) return;
      var value = el.getAttribute('data-copy');
      if (!value) return;
      el.addEventListener('click', function () {
        if (!document.hasFocus()) return;
        copyText(value);
        setTimeout(function () {
          // 已唤起拨号/邮件应用时页面会失焦，此时不再打扰
          if (!document.hasFocus()) return;
          if (isEmail) {
            showToast('邮箱已复制：<strong>' + value + '</strong><br><span class="float-toast-hint">若未自动打开邮件应用，可粘贴发送</span>');
          } else {
            showToast('电话已复制：<strong>' + value + '</strong><br><span class="float-toast-hint">若未自动打开拨号应用，可在手机拨号盘粘贴拨打</span>');
          }
        }, 900);
      });
    }

    // 联系方式从 DOM data-* 读取（由服务端模板注入，不再硬编码）。
    bindClickData('.float-phone', false);
    bindClickData('.float-email', true);
  });
})();
