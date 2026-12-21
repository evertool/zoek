// components/poster-modal/poster-modal.js — 战绩海报生成、预览、转发与保存相册组件
const poster = require('../../utils/poster')

Component({
  properties: {
    visible: {
      type: Boolean,
      value: false,
      observer(val) {
        if (val) {
          this.preparePoster()
        }
      }
    },
    payload: {
      type: Object,
      value: null
    }
  },

  data: {
    generating: false,
    posterPath: '',
    errorMsg: ''
  },

  methods: {
    noop() {},

    onClose() {
      this.triggerEvent('close')
    },

    onRetry() {
      this._cacheKey = ''
      this.setData({ posterPath: '', errorMsg: '' })
      this.preparePoster()
    },

    buildCacheKey(payload) {
      if (!payload) return ''
      return [
        payload.gameID || 0,
        payload.flowCount || 0,
        (payload.players || []).length
      ].join(':')
    },

    preparePoster() {
      var payload = this.data.payload
      if (!payload) {
        this.setData({ generating: false, errorMsg: '牌局数据未就绪，请稍后重试' })
        return
      }
      var key = this.buildCacheKey(payload)
      if (this.data.posterPath && this._cacheKey === key) {
        return
      }
      this.setData({ generating: true, errorMsg: '' })
      // 等弹窗内隐藏 canvas 挂载完成后再获取节点
      setTimeout(() => this.drawAndExport(payload, key, 0), 80)
    },

    drawAndExport(payload, cacheKey, retry) {
      var query = this.createSelectorQuery()
      query.select('#poster-canvas').fields({ node: true, size: true }).exec(res => {
        var node = res && res[0] && res[0].node
        if (!node) {
          if (retry < 5) {
            setTimeout(() => this.drawAndExport(payload, cacheKey, retry + 1), 150)
          } else {
            this.setData({ generating: false, errorMsg: '画布初始化失败，请重试' })
          }
          return
        }

        poster.renderMatchPoster(node, payload).then(meta => {
          xhs.canvasToTempFilePath({
            canvas: node,
            x: 0,
            y: 0,
            width: meta.width,
            height: meta.height,
            destWidth: meta.width * meta.dpr,
            destHeight: meta.height * meta.dpr,
            fileType: 'png',
            quality: 1,
            success: out => {
              this._cacheKey = cacheKey
              this.setData({
                generating: false,
                posterPath: out.tempFilePath,
                errorMsg: ''
              })
            },
            fail: () => {
              this.setData({ generating: false, errorMsg: '海报导出失败，请重试' })
            }
          }, this)
        }).catch(() => {
          this.setData({ generating: false, errorMsg: '海报绘制异常，请重试' })
        })
      })
    },

    // 一键拉起微信原生图片转发菜单（无需相册权限，直接发微信群/好友）
    onShareFriend() {
      var path = this.data.posterPath
      if (!path) return
      if (typeof xhs.showShareImageMenu === 'function') {
        xhs.showShareImageMenu({
          path: path,
          fail: err => {
            if (err && err.errMsg && err.errMsg.indexOf('cancel') !== -1) return
            xhs.showToast({ title: '可长按上方海报直接转发', icon: 'none' })
          }
        })
      } else {
        xhs.showToast({ title: '请长按上方海报直接转发', icon: 'none' })
      }
    },

    // 保存到系统相册（发朋友圈），兼容微信隐私授权弹窗与相册权限拒绝兜底
    onSaveAlbum() {
      var path = this.data.posterPath
      if (!path) return

      var doSave = () => {
        xhs.saveImageToPhotosAlbum({
          filePath: path,
          success: () => {
            xhs.showToast({ title: '已保存到相册', icon: 'success' })
          },
          fail: err => {
            var msg = (err && err.errMsg) || ''
            if (msg.indexOf('cancel') !== -1) return
            if (msg.indexOf('privacy') !== -1 || msg.indexOf('not declared') !== -1) {
              xhs.showToast({ title: '请长按上方海报直接保存', icon: 'none', duration: 2500 })
              return
            }
            if (msg.indexOf('auth deny') !== -1 || msg.indexOf('authorize') !== -1) {
              xhs.showModal({
                title: '需要相册权限',
                content: '请在设置中开启「保存到相册」权限，开启后即可保存战绩海报发朋友圈。',
                confirmText: '去设置',
                success: modalRes => {
                  if (modalRes.confirm) {
                    xhs.openSetting()
                  }
                }
              })
            } else {
              xhs.showToast({ title: '请长按上方海报直接保存', icon: 'none' })
            }
          }
        })
      }

      if (typeof xhs.requirePrivacyAuthorize === 'function') {
        xhs.requirePrivacyAuthorize({
          success: () => doSave(),
          fail: () => {
            xhs.showToast({ title: '请长按上方海报直接保存', icon: 'none', duration: 2500 })
          }
        })
      } else {
        doSave()
      }
    }
  }
})
