// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

(function () {
  var video = document.getElementById('demo-video');
  var videoSrc = document.getElementById('demo-video-src');
  var fallback = document.getElementById('demo-fallback');
  var fallbackTitle = document.getElementById('demo-fallback-title');
  var fallbackCmd = document.getElementById('demo-fallback-cmd');
  var epBadge = document.getElementById('demo-ep-badge');
  var deptBadge = document.getElementById('demo-dept-badge');
  var playerTitle = document.getElementById('demo-player-title');
  var tagline = document.getElementById('demo-tagline');
  var persona = document.getElementById('demo-persona');
  var officeNote = document.getElementById('demo-office-note');
  var differentiator = document.getElementById('demo-differentiator');
  var stepsList = document.getElementById('demo-steps');
  var docsBox = document.getElementById('demo-docs');
  var downloadLink = document.getElementById('demo-download-link');
  var counter = document.getElementById('demo-counter');
  var prevBtn = document.getElementById('demo-prev');
  var nextBtn = document.getElementById('demo-next');
  var cards = [].slice.call(document.querySelectorAll('.demo-card'));
  var filters = [].slice.call(document.querySelectorAll('.demo-filter'));

  if (!video || !cards.length) return;

  var catalog = null;
  var currentIndex = 0;

  function pad2(n) {
    return n < 10 ? '0' + n : String(n);
  }

  function isSafeMediaUrl(url) {
    return typeof url === 'string' && /^\/demos\/media\/[a-z0-9][a-z0-9-]{0,63}\.(mp4|png)$/.test(url);
  }

  function isSafeHttpsUrl(url) {
    return typeof url === 'string' && /^https:\/\//.test(url);
  }

  function visibleEpisodeIndices() {
    if (!catalog || !Array.isArray(catalog.episodes)) return [];
    var indices = [];
    catalog.episodes.forEach(function (ep, idx) {
      var card = cards.find(function (c) { return c.getAttribute('data-episode-id') === ep.id; });
      if (!card || !card.hidden) indices.push(idx);
    });
    return indices;
  }

  function showFallback(ep, customMsg) {
    if (!fallback) return;
    fallback.hidden = false;
    if (fallbackTitle) fallbackTitle.textContent = customMsg || ep.theme;
    if (fallbackCmd) fallbackCmd.textContent = ep ? 'make demos-record ONLY="' + ep.id + '"' : 'make demos-record';
  }

  function hideFallback() {
    if (fallback) fallback.hidden = true;
  }

  function renderEpisode(idx, scrollToPlayer, updateHash) {
    if (!catalog || !catalog.episodes.length) return;
    var total = catalog.episodes.length;
    currentIndex = (idx + total) % total;
    var ep = catalog.episodes[currentIndex];

    hideFallback();
    if (isSafeMediaUrl(ep.poster_url)) video.poster = ep.poster_url;
    if (videoSrc && isSafeMediaUrl(ep.video_url)) videoSrc.src = ep.video_url;
    video.load();

    if (epBadge) epBadge.textContent = 'EPISODE ' + pad2(ep.episode) + ' OF ' + pad2(total);
    if (deptBadge) deptBadge.textContent = ep.department;
    if (playerTitle) playerTitle.textContent = ep.theme;
    if (tagline) tagline.textContent = ep.tagline;
    if (persona) persona.textContent = ep.persona + ' (' + ep.role + ')';
    if (officeNote) officeNote.textContent = '“' + ep.office_note + '”';
    if (differentiator) differentiator.textContent = ep.differentiator;
    if (downloadLink && isSafeMediaUrl(ep.video_url)) downloadLink.href = ep.video_url;
    if (counter) counter.textContent = pad2(ep.episode) + ' / ' + pad2(total);

    if (stepsList) {
      while (stepsList.firstChild) stepsList.removeChild(stepsList.firstChild);
      ep.steps.forEach(function (step) {
        var li = document.createElement('li');
        var strong = document.createElement('strong');
        strong.textContent = step.label;
        var span = document.createElement('span');
        span.textContent = step.explain;
        li.appendChild(strong);
        li.appendChild(span);
        stepsList.appendChild(li);
      });
    }

    if (docsBox) {
      while (docsBox.firstChild) docsBox.removeChild(docsBox.firstChild);
      ep.doc_links.forEach(function (link) {
        if (!isSafeHttpsUrl(link.href)) return;
        var a = document.createElement('a');
        a.href = link.href;
        a.rel = 'noopener';
        a.textContent = link.label + ' ↗';
        docsBox.appendChild(a);
      });
    }

    cards.forEach(function (card) {
      var on = card.getAttribute('data-episode-id') === ep.id;
      card.classList.toggle('active', on);
      card.setAttribute('aria-pressed', on ? 'true' : 'false');
    });

    if (updateHash && window.history && window.history.replaceState) {
      window.history.replaceState(null, '', '#ep-' + ep.id);
    }
    if (scrollToPlayer) {
      video.scrollIntoView({ behavior: 'smooth', block: 'center' });
    }
  }

  function stepVisible(delta) {
    var visible = visibleEpisodeIndices();
    if (!visible.length) return;
    var pos = visible.indexOf(currentIndex);
    var nextPos = pos >= 0 ? (pos + delta + visible.length) % visible.length : 0;
    renderEpisode(visible[nextPos], false, true);
  }

  video.addEventListener('error', function () {
    if (catalog && catalog.episodes[currentIndex]) {
      showFallback(catalog.episodes[currentIndex]);
    }
  });
  if (videoSrc) {
    videoSrc.addEventListener('error', function () {
      if (catalog && catalog.episodes[currentIndex]) {
        showFallback(catalog.episodes[currentIndex]);
      }
    });
  }
  video.addEventListener('loadeddata', hideFallback);

  if (prevBtn) prevBtn.addEventListener('click', function () { stepVisible(-1); });
  if (nextBtn) nextBtn.addEventListener('click', function () { stepVisible(1); });

  cards.forEach(function (card) {
    card.addEventListener('click', function () {
      if (!catalog) return;
      var id = card.getAttribute('data-episode-id');
      var idx = catalog.episodes.findIndex(function (e) { return e.id === id; });
      if (idx >= 0) renderEpisode(idx, true, true);
    });
  });

  filters.forEach(function (btn) {
    btn.addEventListener('click', function () {
      var aud = btn.getAttribute('data-audience');
      filters.forEach(function (b) { b.setAttribute('aria-pressed', b === btn ? 'true' : 'false'); });
      cards.forEach(function (card) {
        if (aud === 'All') {
          card.hidden = false;
        } else {
          var list = (card.getAttribute('data-audiences') || '').split('|');
          card.hidden = list.indexOf(aud) === -1;
        }
      });
      var visible = visibleEpisodeIndices();
      if (visible.length && visible.indexOf(currentIndex) === -1) {
        renderEpisode(visible[0], false, true);
      }
    });
  });

  window.addEventListener('hashchange', function () {
    if (!catalog) return;
    var hash = (window.location.hash || '').replace(/^#ep-/, '');
    if (!hash) return;
    var idx = catalog.episodes.findIndex(function (e) { return e.id === hash; });
    if (idx >= 0 && idx !== currentIndex) renderEpisode(idx, false, false);
  });

  fetch('/demos/catalog.json')
    .then(function (r) { return r.ok ? r.json() : null; })
    .then(function (data) {
      if (!data || !Array.isArray(data.episodes) || !data.episodes.length) {
        showFallback(null, 'Demo catalog unavailable');
        return;
      }
      catalog = data;
      var hash = (window.location.hash || '').replace(/^#ep-/, '');
      var startIdx = hash ? catalog.episodes.findIndex(function (e) { return e.id === hash; }) : 0;
      renderEpisode(startIdx >= 0 ? startIdx : 0, false, Boolean(hash));
    })
    .catch(function () {
      showFallback(null, 'Unable to load demo catalog');
    });
})();
