package clientutils

import (
	"net/http"
	"path"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
)

type UserAgent struct {
	Product  string
	Version  string
	Comments []string
}

func (u *UserAgent) AddComment(comment string, idx int) {
	if idx < 0 || idx >= len(u.Comments) {
		u.Comments = append(u.Comments, comment)
	} else {
		u.Comments = slices.Insert(u.Comments, idx, comment)
	}
}

func (u *UserAgent) String() string {
	var buf strings.Builder

	buf.WriteString(u.Product)

	if len(u.Version) > 0 {
		buf.WriteString("/" + u.Version)
	}

	if size := len(u.Comments); size > 0 {
		buf.WriteString(" (")

		for i, x := 0, size-1; i < size; i++ {
			buf.WriteString(u.Comments[i])

			if i != x {
				buf.WriteString("; ")
			}
		}

		buf.WriteString(")")
	}

	return buf.String()
}

func UserAgentModifier[T any](agent string) RequestModifier {
	if agent == "" {
		agent = DefaultUserAgent[T]()
	}

	return func(req *http.Request) error {
		if agent != "" && req.Header.Get("user-agent") == "" {
			req.Header.Set("user-agent", agent)
		}
		return nil
	}
}

func DefaultUserAgent[T any]() string {
	var (
		pkgPath  = reflect.TypeFor[T]().PkgPath()
		pkgName  = moduleBaseName(pkgPath)
		pkgOwner = moduleBaseName(path.Dir(pkgPath))
		agent    = UserAgent{Product: pkgName}
	)

	if pkgOwner != "" && pkgOwner != "." {
		agent.Product = pkgOwner + "-" + agent.Product
	}

	if agent.Product == "" {
		agent.Product = "http-client"
	}

	if info, ok := debug.ReadBuildInfo(); ok {
		if pkgPath == info.Main.Path {
			if v := cleanVersion(info.Main.Version); v != "" {
				agent.Version = v
			}

			var (
				vcs      string
				revision string
			)

			for _, setting := range info.Settings {
				switch setting.Key {
				case "vcs":
					vcs = setting.Value
				case "vcs.revision":
					if len(setting.Value) > 7 {
						revision = setting.Value[:7]
					} else {
						revision = setting.Value
					}
				}
			}

			if revision != "" {
				if vcs != "" {
					revision = vcs + "+" + revision
				}

				agent.AddComment(revision, -1)
			}
		} else {
			var (
				mainName    = moduleBaseName(info.Main.Path)
				mainVersion = cleanVersion(info.Main.Version)
			)

			for _, dependency := range info.Deps {
				module := dependency
				if module.Replace != nil {
					module = module.Replace
				}

				depBase := moduleBaseName(dependency.Path)

				if dependency.Path == pkgPath {
					if v := cleanVersion(module.Version); v != "" {
						agent.Version = v
					}
				} else if mainName != "" && mainVersion == "dev" && depBase == mainName {
					if v := cleanVersion(module.Version); v != "" && v != "dev" {
						mainVersion = v
					}
				} else if pkgName != "" && depBase == pkgName {
					wrappedOwner, wrappedName := moduleBaseName(path.Dir(dependency.Path)), pkgName
					if wrappedOwner != "" && wrappedOwner != "." {
						wrappedName = wrappedOwner + "-" + wrappedName
					}
					if v := cleanVersion(module.Version); v != "" {
						agent.AddComment(wrappedName+"/"+v, -1)
					}
				}
			}

			if info.Main.Path != "" {
				if mainVersion != "" && mainVersion != "dev" {
					agent.AddComment(mainName+"/"+mainVersion, 0)
				} else {
					agent.AddComment(mainName, 0)
				}
			}
		}
	}

	if pkgPath != "" {
		agent.AddComment("+https://"+pkgPath, -1)
	}

	return agent.String()
}

func cleanVersion(v string) string {
	if v == "" || v == "(devel)" {
		return "dev"
	}

	return strings.TrimPrefix(v, "v")
}

func isNumeric(s string) bool {
	if len(s) == 0 {
		return false
	}

	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func moduleBaseName(modPath string) string {
	if modPath == "" {
		return ""
	}

	base := path.Base(modPath)

	if len(base) >= 2 && base[0] == 'v' && isNumeric(base[1:]) {
		return path.Base(path.Dir(modPath))
	}

	return base
}
