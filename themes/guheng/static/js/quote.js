/* quote.js — 询盘表单提交（TASK-07）
 *
 * 设计要点：
 *   - 不依赖任何框架，主题无构建步骤；
 *   - 前端校验只为体验，后端仍会全量校验；
 *   - 提交中禁用按钮防重复点击；
 *   - 成功/失败文案从 data-* 读取，避免在 JS 里硬编码多语言。
 */
(function () {
  'use strict';

  var form = document.getElementById('quote-form');
  if (!form) return;

  var btn = document.getElementById('quote-submit');
  var status = document.getElementById('quote-status');
  var submitText = btn ? btn.textContent : '';

  var msg = {
    ok: form.getAttribute('data-msg-success') || 'Thank you.',
    err: form.getAttribute('data-msg-error') || 'Submission failed.',
    sending: form.getAttribute('data-msg-sending') || 'Sending...'
  };

  function setStatus(text, kind) {
    if (!status) return;
    status.textContent = text || '';
    status.className = 'quote-status' + (kind ? ' is-' + kind : '');
  }

  function fieldOf(input) {
    var el = input;
    while (el && el !== form) {
      if (el.classList && el.classList.contains('quote-field')) return el;
      el = el.parentNode;
    }
    return null;
  }

  function clearInvalid() {
    var nodes = form.querySelectorAll('.quote-field.is-invalid');
    for (var i = 0; i < nodes.length; i++) nodes[i].classList.remove('is-invalid');
  }

  // 必填项用 HTML5 约束做一次前置校验，避免明显无效的请求打到后端。
  function validate() {
    clearInvalid();
    var required = form.querySelectorAll('[required]');
    for (var i = 0; i < required.length; i++) {
      var input = required[i];
      if (!input.value.trim() || !input.checkValidity()) {
        var f = fieldOf(input);
        if (f) f.classList.add('is-invalid');
        input.focus();
        return false;
      }
    }
    return true;
  }

  // 只提交表单内已知字段，防止意外带上浏览器自动填充的其他内容。
  function collect() {
    var names = ['name', 'company', 'email', 'country', 'industry', 'product_type',
      'capacity', 'pressure', 'fuel', 'application', 'timeline', 'message',
      'source_page', 'website'];
    var data = {};
    for (var i = 0; i < names.length; i++) {
      var el = form.elements[names[i]];
      data[names[i]] = el ? String(el.value || '').trim() : '';
    }
    data.source_url = window.location.href;
    // 语言由 <html lang> 决定，与前台语言前缀一致。
    var lang = (document.documentElement.getAttribute('lang') || 'en').toLowerCase();
    data.lang = lang.indexOf('zh') === 0 ? 'zh' : 'en';
    return data;
  }

  form.addEventListener('submit', function (e) {
    e.preventDefault();
    if (!validate()) return;

    if (btn) { btn.disabled = true; btn.textContent = msg.sending; }
    setStatus('', '');

    fetch('/api/public/inquiry', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(collect())
    }).then(function (res) {
      return res.json().catch(function () { return {}; }).then(function (body) {
        return { ok: res.ok, status: res.status, body: body };
      });
    }).then(function (r) {
      if (r.ok) {
        form.reset();
        setStatus(msg.ok, 'ok');
        // 成功后滚动到提示，确保移动端用户看到。
        if (status && status.scrollIntoView) {
          status.scrollIntoView({ block: 'center', behavior: 'smooth' });
        }
        return;
      }
      var text = (r.body && r.body.message) ? r.body.message : msg.err;
      setStatus(text, 'error');
    }).catch(function () {
      setStatus(msg.err, 'error');
    }).then(function () {
      if (btn) { btn.disabled = false; btn.textContent = submitText; }
    });
  });

  // 输入时清掉错误态，避免红框一直挂着。
  form.addEventListener('input', function (e) {
    var f = fieldOf(e.target);
    if (f && f.classList.contains('is-invalid') && e.target.value.trim()) {
      f.classList.remove('is-invalid');
    }
  });
})();
